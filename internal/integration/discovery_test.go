package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/smerphy/resilience-battlestation/internal/analysis"
	"github.com/smerphy/resilience-battlestation/internal/discovery"
	"github.com/smerphy/resilience-battlestation/internal/graph"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

// fakeSource is a connector whose snapshot the test controls.
type fakeSource struct {
	snapshot discovery.Snapshot
	err      error
}

func (f *fakeSource) Discover(context.Context) (discovery.Snapshot, error) {
	// Return copies: the service normalises what it is given in place.
	snap := discovery.Snapshot{
		Entities:      append([]discovery.ObservedEntity(nil), f.snapshot.Entities...),
		Relationships: append([]discovery.ObservedRelationship(nil), f.snapshot.Relationships...),
	}
	return snap, f.err
}

// catalog mirrors data/synthetic-bank/discovery/backstage-catalog.json.
func catalog() discovery.Snapshot {
	app := func(id, name string) discovery.ObservedEntity {
		return discovery.ObservedEntity{ExternalID: id, Kind: "application", Name: name, Attributes: map[string]any{"lifecycle": "production"}}
	}
	return discovery.Snapshot{
		Entities: []discovery.ObservedEntity{
			app("gateway", "Payments gateway"),
			app("mobile", "mobile banking api"), // matches despite the case
			app("notifications", "Payment notification service"),
			{ExternalID: "queue", Kind: "datastore", Name: "Notifications queue"},
			{ExternalID: "payments-ops", Kind: "team", Name: "Payments operations"},
		},
		Relationships: []discovery.ObservedRelationship{
			{Type: "depends_on", Source: "gateway", Target: "notifications"},
			{Type: "depends_on", Source: "mobile", Target: "gateway"},
			{Type: "depends_on", Source: "notifications", Target: "queue"},
			{Type: "owned_by", Source: "notifications", Target: "payments-ops"},
		},
	}
}

type driftList struct {
	Items []struct {
		discovery.Item
		AffectedServices []string `json:"affected_services"`
	} `json:"items"`
}

type discoveryEnv struct {
	t        *testing.T
	st       *store.Store
	tenantID uuid.UUID
	api      apiClient
	source   *fakeSource
	id       string
}

func newDiscoveryEnv(t *testing.T, mode string) *discoveryEnv {
	t.Helper()
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	apply(t, st, tenantID, loadBank(t))
	env := &discoveryEnv{t: t, st: st, tenantID: tenantID, api: newAPI(t, st, tenantID), source: &fakeSource{snapshot: catalog()}}
	env.api.discovery.Build = func(string, json.RawMessage, string) (discovery.Connector, error) { return env.source, nil }

	defs := []discovery.Definition{{
		Name: "catalogue", Kind: discovery.KindBackstage, Mode: mode, Enabled: true,
		Config: json.RawMessage(`{"base_url":"https://backstage.example"}`), SecretRef: "env:UNUSED_IN_TESTS",
	}}
	if err := env.api.discovery.ApplyDefinitions(context.Background(), "tester", defs); err != nil {
		t.Fatalf("apply definitions: %v", err)
	}
	statuses, err := env.api.discovery.List(context.Background())
	if err != nil || len(statuses) != 1 {
		t.Fatalf("list connectors: %v, %d", err, len(statuses))
	}
	env.id = statuses[0].ID
	return env
}

func (e *discoveryEnv) run() discovery.Run {
	e.t.Helper()
	tick()
	run, err := e.api.discovery.Run(context.Background(), e.id, "tester")
	if err != nil {
		e.t.Fatalf("run: %v", err)
	}
	return run
}

// open returns the open drift items keyed by type and subject.
func (e *discoveryEnv) open() map[string]string {
	e.t.Helper()
	var list driftList
	if status := e.api.do(http.MethodGet, "/v1/drift", viewerToken, nil, &list); status != http.StatusOK {
		e.t.Fatalf("list drift: status %d", status)
	}
	items := map[string]string{}
	for _, it := range list.Items {
		items[it.Type+" "+it.SubjectKey] = it.ID
	}
	return items
}

func (e *discoveryEnv) expectOpen(want ...string) map[string]string {
	e.t.Helper()
	got := e.open()
	if len(got) != len(want) {
		e.t.Errorf("open drift = %v, want %v", keys(got), want)
	}
	for _, key := range want {
		if _, ok := got[key]; !ok {
			e.t.Errorf("no open drift item %q in %v", key, keys(got))
		}
	}
	return got
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func (e *discoveryEnv) entityNamed(name string) (graph.Entity, bool) {
	now := time.Now()
	for _, entity := range project(e.t, e.st, e.tenantID, now, now).Entities() {
		if entity.Name == name {
			return entity, true
		}
	}
	return graph.Entity{}, false
}

func TestDiscoveryReviewWorkflow(t *testing.T) {
	env := newDiscoveryEnv(t, discovery.ModeReview)
	api := env.api
	post := http.MethodPost
	entities := `select count(*) from entity_current`
	before := count(t, env.st, env.tenantID, entities)

	// First run: everything waits for a person, and the graph is untouched.
	run := env.run()
	if run.Status != "succeeded" || run.Stats.DriftOpened != 5 || run.Stats.ObservationsRecorded != 9 || run.Stats.AutoApplied != 0 {
		t.Fatalf("first run: %+v", run)
	}
	open := env.expectOpen("entity_match gateway", "entity_match mobile", "entity_match payments-ops",
		"entity_new notifications", "entity_new queue")
	if n := count(t, env.st, env.tenantID, entities); n != before {
		t.Errorf("review mode changed the graph: %d entities, was %d", n, before)
	}
	// Running again with nothing changed adds nothing.
	if again := env.run(); again.Stats.DriftOpened != 0 || again.Stats.ObservationsRecorded != 0 || again.Stats.DriftOpen != 5 {
		t.Errorf("second run: %+v", again.Stats)
	}

	// Roles and input.
	gatewayID := entityIDByKey(t, env.st, env.tenantID, "app-payments-gateway")
	mobileID := entityIDByKey(t, env.st, env.tenantID, "app-mobile-api")
	ledgerDB := entityIDByKey(t, env.st, env.tenantID, "db-ledger")
	matchGateway := "/v1/drift/" + open["entity_match gateway"]
	api.expect(http.StatusUnauthorized, http.MethodGet, "/v1/drift", "", nil)
	api.expect(http.StatusForbidden, http.MethodGet, "/v1/connectors", noRoleToken, nil)
	api.expect(http.StatusForbidden, post, matchGateway+"/accept", viewerToken, map[string]any{"entity_id": gatewayID})
	api.expect(http.StatusForbidden, post, "/v1/connectors/"+env.id+"/run", viewerToken, nil)
	api.expect(http.StatusUnprocessableEntity, http.MethodGet, "/v1/drift?status=bogus", viewerToken, nil)
	api.expect(http.StatusUnprocessableEntity, post, matchGateway+"/accept", editorToken, nil)
	api.expect(http.StatusUnprocessableEntity, post, matchGateway+"/accept", editorToken, map[string]any{"entity_id": ledgerDB})
	api.expect(http.StatusUnprocessableEntity, post, matchGateway+"/dismiss", editorToken, map[string]any{"note": " "})
	api.expect(http.StatusNotFound, post, "/v1/drift/"+uuid.NewString()+"/accept", editorToken, nil)

	// Link two matches, record one new entity, dismiss the other.
	api.expect(http.StatusNoContent, post, matchGateway+"/accept", editorToken, map[string]any{"entity_id": gatewayID})
	api.expect(http.StatusConflict, post, matchGateway+"/accept", editorToken, map[string]any{"entity_id": gatewayID})
	api.expect(http.StatusNoContent, post, "/v1/drift/"+open["entity_match mobile"]+"/accept", editorToken, map[string]any{"entity_id": mobileID})
	api.expect(http.StatusNoContent, post, "/v1/drift/"+open["entity_new notifications"]+"/accept", editorToken, nil)
	api.expect(http.StatusNoContent, post, "/v1/drift/"+open["entity_new queue"]+"/dismiss", editorToken,
		map[string]any{"note": "Test queue, not in production."})

	created, ok := env.entityNamed("Payment notification service")
	if !ok || created.Source != "observed" || created.Attestation.Status != graph.AttestationUnattested {
		t.Fatalf("accepted entity: %+v, found %v", created, ok)
	}
	// Linking leaves the declared record as it was.
	if gateway, _ := env.entityNamed("Payments gateway"); gateway.ID != gatewayID || gateway.Source != "imported" {
		t.Errorf("linked gateway: %+v", gateway)
	}

	// Next run: relationships between linked entities surface. The dismissed
	// queue stays dismissed, and its relationship waits with it.
	run = env.run()
	open = env.expectOpen("entity_match payments-ops",
		"relationship_new depends_on gateway notifications", "relationship_new depends_on mobile gateway")
	if run.Stats.DriftOpened != 2 {
		t.Errorf("third run opened %d", run.Stats.DriftOpened)
	}
	var list driftList
	api.do(http.MethodGet, "/v1/drift", viewerToken, nil, &list)
	for _, it := range list.Items {
		if it.SubjectKey == "depends_on gateway notifications" {
			if len(it.AffectedServices) == 0 || it.AffectedServices[0] != "Make a payment" {
				t.Errorf("affected services = %v", it.AffectedServices)
			}
		}
	}

	// Accepting the dependency changes the analysis: the new service is on the
	// payment path with nothing to stand in for it.
	api.expect(http.StatusNoContent, post, "/v1/drift/"+open["relationship_new depends_on gateway notifications"]+"/accept", editorToken, nil)
	var got analysisResponse
	api.do(http.MethodGet, "/v1/analysis", viewerToken, nil, &got)
	if find(got.Result, analysis.TypeSinglePointOfFailure, "Payment notification service") == nil {
		t.Error("accepted dependency is not reflected in the analysis")
	}
	afterAccept := time.Now()

	// The source changes the entity it owns.
	env.source.snapshot.Entities[2].Name = "Payment notifications"
	env.run()
	open = env.expectOpen("entity_match payments-ops", "relationship_new depends_on mobile gateway", "entity_changed notifications")
	api.expect(http.StatusNoContent, post, "/v1/drift/"+open["entity_changed notifications"]+"/accept", editorToken, nil)
	if renamed, ok := env.entityNamed("Payment notifications"); !ok || renamed.ID != created.ID || renamed.VersionID == created.VersionID {
		t.Errorf("renamed entity: %+v, found %v", renamed, ok)
	}
	// A change to a record a person declared is not drift.
	env.source.snapshot.Entities[0].Description = "Edited in the catalogue"
	env.run()
	env.expectOpen("entity_match payments-ops", "relationship_new depends_on mobile gateway")

	// The source stops reporting the entity and its relationship.
	env.source.snapshot.Entities = append(env.source.snapshot.Entities[:2], env.source.snapshot.Entities[3:]...)
	env.run()
	open = env.expectOpen("entity_match payments-ops", "relationship_new depends_on mobile gateway", "entity_missing notifications")
	// Nothing is retired until a person agrees.
	if _, ok := env.entityNamed("Payment notifications"); !ok {
		t.Fatal("missing entity was retired without review")
	}
	api.expect(http.StatusNoContent, post, "/v1/drift/"+open["entity_missing notifications"]+"/accept", editorToken,
		map[string]any{"note": "Decommissioned."})
	if _, ok := env.entityNamed("Payment notifications"); ok {
		t.Error("retired entity is still in the current map")
	}
	api.do(http.MethodGet, "/v1/analysis", viewerToken, nil, &got)
	if find(got.Result, analysis.TypeSinglePointOfFailure, "Payment notifications") != nil {
		t.Error("retired entity is still in the analysis")
	}
	// History keeps it.
	past := project(t, env.st, env.tenantID, afterAccept, time.Now())
	if _, ok := past.Entity(created.ID); !ok {
		t.Error("retired entity is gone from history")
	}
	if n := len(past.Traverse(created.ID, graph.Dependents, 1)); n == 0 {
		t.Error("retired entity's relationship is gone from history")
	}
	// Once retired, its relationship raises nothing further.
	env.run()
	env.expectOpen("entity_match payments-ops", "relationship_new depends_on mobile gateway")

	// The source reports it again: it comes back as a change to review.
	env.source.snapshot = catalog()
	env.run()
	env.expectOpen("entity_match payments-ops", "relationship_new depends_on mobile gateway", "entity_changed notifications")

	// A source that returns nothing fails the run and changes nothing.
	env.source.snapshot = discovery.Snapshot{}
	if run := env.run(); run.Status != "failed" || run.Error == "" {
		t.Errorf("empty snapshot: %+v", run)
	}
	env.expectOpen("entity_match payments-ops", "relationship_new depends_on mobile gateway", "entity_changed notifications")
	env.source.err = errors.New("catalogue is down")
	if run := env.run(); run.Status != "failed" || run.Error != "catalogue is down" {
		t.Errorf("failed fetch: %+v", run)
	}

	// Every decision and run is audited, and resolved items are immutable.
	for action, want := range map[string]int{"drift.accept": 6, "drift.dismiss": 1, "connector.run": 10, "connector.configure": 1} {
		if n := count(t, env.st, env.tenantID, `select count(*) from audit_log where action = '`+action+`'`); n != want {
			t.Errorf("audit entries for %s = %d, want %d", action, n, want)
		}
	}
	var dismissed driftList
	api.do(http.MethodGet, "/v1/drift?status=dismissed", viewerToken, nil, &dismissed)
	if len(dismissed.Items) != 1 || dismissed.Items[0].Note == nil || *dismissed.Items[0].ResolvedBy != "ed@haldenvale.example" {
		t.Errorf("dismissed items: %+v", dismissed.Items)
	}
	api.expect(http.StatusConflict, post, "/v1/drift/"+dismissed.Items[0].ID+"/accept", editorToken, nil)
}

func TestDiscoveryAutoMode(t *testing.T) {
	env := newDiscoveryEnv(t, discovery.ModeAuto)

	run := env.run()
	// Two new entities and the relationship between them are applied. Matches
	// to declared records still wait for a person.
	if run.Status != "succeeded" || run.Stats.AutoApplied != 3 || run.Stats.DriftOpen != 3 {
		t.Fatalf("auto run: %+v", run)
	}
	env.expectOpen("entity_match gateway", "entity_match mobile", "entity_match payments-ops")
	service, ok := env.entityNamed("Payment notification service")
	if !ok {
		t.Fatal("new entity was not created")
	}
	now := time.Now()
	deps := project(t, env.st, env.tenantID, now, now).Traverse(service.ID, graph.Dependencies, 1)
	if len(deps) != 1 || deps[0].Entity.Name != "Notifications queue" {
		t.Errorf("dependencies of the new entity: %+v", deps)
	}
	if n := count(t, env.st, env.tenantID, `
		select count(*) from relationship_current where source = 'observed' and dependency_mode = 'hard' and confidence < 1`); n != 1 {
		t.Errorf("observed relationships = %d, want 1", n)
	}
	if n := count(t, env.st, env.tenantID, `
		select count(*) from drift_item where status = 'accepted' and resolved_by = 'connector:catalogue'`); n != 3 {
		t.Errorf("auto-accepted items = %d, want 3", n)
	}

	// A change to its own record is applied; a disappearance is not.
	env.source.snapshot.Entities[2].Name = "Payment notifications"
	env.source.snapshot.Entities = append(env.source.snapshot.Entities[:3], env.source.snapshot.Entities[4:]...)
	run = env.run()
	if run.Stats.AutoApplied != 1 {
		t.Errorf("auto-applied on change = %d, want 1", run.Stats.AutoApplied)
	}
	if _, ok := env.entityNamed("Payment notifications"); !ok {
		t.Error("change to an observed entity was not applied")
	}
	if _, ok := env.entityNamed("Notifications queue"); !ok {
		t.Error("missing entity was retired without review")
	}
	env.expectOpen("entity_match gateway", "entity_match mobile", "entity_match payments-ops", "entity_missing queue")
}

func TestConnectorRunsAndDefinitions(t *testing.T) {
	env := newDiscoveryEnv(t, discovery.ModeReview)
	ctx := context.Background()
	svc := env.api.discovery

	// Starting through the API returns at once and the run completes behind it.
	var started discovery.Run
	if status := env.api.do(http.MethodPost, "/v1/connectors/"+env.id+"/run", editorToken, nil, &started); status != http.StatusAccepted || started.Status != "running" {
		t.Fatalf("start run: status %d, %+v", status, started)
	}
	var list struct {
		Connectors []struct {
			Name      string         `json:"name"`
			OpenDrift int            `json:"open_drift"`
			LastRun   *discovery.Run `json:"last_run"`
			Config    any            `json:"config"`
			SecretRef any            `json:"secret_ref"`
		} `json:"connectors"`
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		env.api.do(http.MethodGet, "/v1/connectors", viewerToken, nil, &list)
		if list.Connectors[0].LastRun.Status != "running" || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	c := list.Connectors[0]
	if c.LastRun.Status != "succeeded" || c.LastRun.StartedBy != "ed@haldenvale.example" || c.OpenDrift != 5 {
		t.Errorf("connector after run: %+v, last run %+v", c, c.LastRun)
	}
	if c.Config != nil || c.SecretRef != nil {
		t.Error("the API exposes connector settings")
	}

	// Only one run of a connector at a time.
	if _, _, err := svc.Start(ctx, env.id, "first"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Start(ctx, env.id, "second"); !errors.Is(err, discovery.ErrAlreadyRunning) {
		t.Errorf("second start: %v", err)
	}
	env.api.expect(http.StatusConflict, http.MethodPost, "/v1/connectors/"+env.id+"/run", editorToken, nil)

	// Definitions are validated before anything is saved.
	seconds := 60.0
	for name, def := range map[string]discovery.Definition{
		"bad name":       {Name: "Bad Name", Kind: discovery.KindBackstage, Config: json.RawMessage(`{"base_url":"https://x.example"}`)},
		"unknown kind":   {Name: "x", Kind: "telepathy"},
		"bad config":     {Name: "x", Kind: discovery.KindBackstage, Config: json.RawMessage(`{"base_url":""}`)},
		"bad mode":       {Name: "x", Kind: discovery.KindAWSConfig, Mode: "yolo", Config: json.RawMessage(`{"region":"eu-west-2"}`)},
		"short interval": {Name: "x", Kind: discovery.KindAWSConfig, IntervalSeconds: &seconds, Config: json.RawMessage(`{"region":"eu-west-2"}`)},
		"inline secret":  {Name: "x", Kind: discovery.KindBackstage, SecretRef: "hunter2", Config: json.RawMessage(`{"base_url":"https://x.example"}`)},
		"kind change":    {Name: "catalogue", Kind: discovery.KindAWSConfig, Config: json.RawMessage(`{"region":"eu-west-2"}`)},
		"import source":  {Name: "synthetic-bank", Kind: discovery.KindAWSConfig, Config: json.RawMessage(`{"region":"eu-west-2"}`)},
	} {
		if err := svc.ApplyDefinitions(ctx, "tester", []discovery.Definition{def}); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if statuses, _ := svc.List(ctx); len(statuses) != 1 {
		t.Errorf("connectors after rejected definitions: %d", len(statuses))
	}

	// A disabled connector does not run, and the scheduler runs what is due.
	interval := 300.0
	def := discovery.Definition{Name: "scheduled", Kind: discovery.KindAWSConfig, Enabled: true, IntervalSeconds: &interval,
		Config: json.RawMessage(`{"region":"eu-west-2"}`)}
	off := discovery.Definition{Name: "off", Kind: discovery.KindAWSConfig, Enabled: false, IntervalSeconds: &interval,
		Config: json.RawMessage(`{"region":"eu-west-2"}`)}
	if err := svc.ApplyDefinitions(ctx, "tester", []discovery.Definition{def, off}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RunByName(ctx, "off", "tester"); !errors.Is(err, store.ErrConflict) {
		t.Errorf("run disabled connector: %v", err)
	}
	if _, err := svc.RunByName(ctx, "nope", "tester"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("run unknown connector: %v", err)
	}
	scheduled := `select count(*) from connector_run r join connector c on c.id = r.connector_id where c.name = 'scheduled'`
	svc.RunDue(ctx)
	svc.RunDue(ctx)
	if n := count(t, env.st, env.tenantID, scheduled+` and r.started_by = 'scheduler' and r.status = 'succeeded'`); n != 1 {
		t.Errorf("scheduled runs = %d, want 1", n)
	}
	if n := count(t, env.st, env.tenantID, `select count(*) from connector_run r join connector c on c.id = r.connector_id where c.name = 'off'`); n != 0 {
		t.Errorf("disabled connector ran %d times", n)
	}
}

func TestDiscoveryRelationshipRemoved(t *testing.T) {
	env := newDiscoveryEnv(t, discovery.ModeAuto)
	env.run()
	open := env.open()

	// The source keeps both entities but no longer links them.
	env.source.snapshot.Relationships = env.source.snapshot.Relationships[:2]
	env.run()
	var id string
	for key, itemID := range env.open() {
		if _, was := open[key]; !was {
			if id != "" {
				t.Fatalf("more than one new item: %v", keys(env.open()))
			}
			id = itemID
		}
	}
	var list driftList
	env.api.do(http.MethodGet, "/v1/drift", viewerToken, nil, &list)
	for _, it := range list.Items {
		if it.ID == id && (it.Type != discovery.DriftRelationshipMissing || it.Detail.Relationship.Target.Name != "Notifications queue") {
			t.Fatalf("new item: %+v", it.Item)
		}
	}
	if id == "" {
		t.Fatal("removed relationship raised nothing")
	}
	current := `select count(*) from relationship_current where source = 'observed'`
	if n := count(t, env.st, env.tenantID, current); n != 1 {
		t.Fatalf("relationship was retired without review: %d", n)
	}
	env.api.expect(http.StatusNoContent, http.MethodPost, "/v1/drift/"+id+"/accept", editorToken, nil)
	if n := count(t, env.st, env.tenantID, current); n != 0 {
		t.Errorf("observed relationships after accepting = %d", n)
	}
	if run := env.run(); run.Stats.DriftOpened != 0 {
		t.Errorf("retired relationship raised again: %+v", run.Stats)
	}
}
