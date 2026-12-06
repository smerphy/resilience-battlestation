// Package integration exercises migrations, import, point-in-time reads and
// the HTTP API against a real PostgreSQL server.
//
// Set BATTLESTATION_TEST_ADMIN_URL to a superuser connection string, for
// example postgres://postgres@localhost:5432/postgres. Tests are skipped
// without it. Each test creates and drops its own database.
package integration

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/smerphy/resilience-battlestation/db"
	"github.com/smerphy/resilience-battlestation/internal/auth"
	"github.com/smerphy/resilience-battlestation/internal/discovery"
	"github.com/smerphy/resilience-battlestation/internal/graph"
	"github.com/smerphy/resilience-battlestation/internal/httpapi"
	"github.com/smerphy/resilience-battlestation/internal/importer"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

const (
	loginRole     = "battlestation_test_login"
	loginPassword = "test-only"
)

// newStore creates a migrated database and returns a store connected as a
// login role that only has the application's privileges.
func newStore(t *testing.T) *store.Store {
	t.Helper()
	adminURL := os.Getenv("BATTLESTATION_TEST_ADMIN_URL")
	if adminURL == "" {
		t.Skip("BATTLESTATION_TEST_ADMIN_URL not set")
	}
	ctx := context.Background()

	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	dbName := "bs_test_" + hex.EncodeToString(suffix)

	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	if _, err := admin.Exec(ctx, "create database "+dbName); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, "drop database if exists "+dbName+" with (force)")
		_ = admin.Close(ctx)
	})

	parsed, err := url.Parse(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + dbName
	migrateURL := parsed.String()

	applied, err := store.Migrate(ctx, migrateURL, db.Migrations, "migrations")
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if len(applied) < 3 {
		t.Fatalf("applied %v, want at least three migrations", applied)
	}
	again, err := store.Migrate(ctx, migrateURL, db.Migrations, "migrations")
	if err != nil || len(again) != 0 {
		t.Fatalf("second migrate applied %v (err %v), want nothing", again, err)
	}

	// Roles are cluster-wide, so parallel test databases share this one.
	_, err = admin.Exec(ctx, "create role "+loginRole+" login password '"+loginPassword+"' in role battlestation_app")
	var pgErr *pgconn.PgError
	if err != nil && !(errors.As(err, &pgErr) && (pgErr.Code == "42710" || pgErr.Code == "23505")) {
		t.Fatalf("create login role: %v", err)
	}

	parsed.User = url.UserPassword(loginRole, loginPassword)
	st, err := store.Open(ctx, parsed.String())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(st.Close)
	return st
}

func newTenant(t *testing.T, st *store.Store, slug string) uuid.UUID {
	t.Helper()
	tenant, err := st.CreateTenant(context.Background(), store.Tenant{Slug: slug, Name: slug})
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	return tenant.ID
}

func loadBank(t *testing.T) *importer.Document {
	t.Helper()
	f, err := os.Open("../../data/synthetic-bank/bank.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	doc, err := importer.LoadYAML(f)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func apply(t *testing.T, st *store.Store, tenantID uuid.UUID, doc *importer.Document) importer.Result {
	t.Helper()
	result, err := importer.Apply(context.Background(), st, tenantID, "test", doc)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	return result
}

func entityIDByKey(t *testing.T, st *store.Store, tenantID uuid.UUID, key string) string {
	t.Helper()
	var id string
	err := st.InTenantTx(context.Background(), tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(),
			`select entity_id::text from entity_external_ref where external_id = $1`, key).Scan(&id)
	})
	if err != nil {
		t.Fatalf("look up %s: %v", key, err)
	}
	return id
}

func count(t *testing.T, st *store.Store, tenantID uuid.UUID, sql string) int {
	t.Helper()
	var n int
	err := st.InTenantTx(context.Background(), tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), sql).Scan(&n)
	})
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func project(t *testing.T, st *store.Store, tenantID uuid.UUID, validAt, knownAt time.Time) *graph.Projection {
	t.Helper()
	p, err := st.LoadProjection(context.Background(), tenantID, validAt, knownAt)
	if err != nil {
		t.Fatalf("load projection: %v", err)
	}
	return p
}

// tick returns a timestamp strictly between two database transactions.
func tick() time.Time {
	time.Sleep(25 * time.Millisecond)
	now := time.Now()
	time.Sleep(25 * time.Millisecond)
	return now
}

func TestImportIsIdempotentAndBitemporal(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	doc := loadBank(t)

	beforeImport := tick()
	first := apply(t, st, tenantID, doc)
	if first.Entities.Created != len(doc.Entities) || first.Relationships.Created != len(doc.Relationships) {
		t.Fatalf("first import: %+v", first)
	}
	if first.ImportantBusinessServices.Created != 4 || first.ImpactTolerances.Created != 6 || first.RecoveryObjectives.Created != 9 {
		t.Fatalf("first import regulatory facts: %+v", first)
	}

	second := apply(t, st, tenantID, doc)
	if second.Changed() {
		t.Fatalf("second import changed data: %+v", second)
	}
	if second.Entities.Unchanged != len(doc.Entities) || second.Relationships.Unchanged != len(doc.Relationships) {
		t.Fatalf("second import: %+v", second)
	}
	versions := count(t, st, tenantID, `select count(*) from entity_version`)
	if versions != len(doc.Entities) {
		t.Fatalf("%d entity versions after a no-op import, want %d", versions, len(doc.Entities))
	}

	afterImport := tick()

	// A real-world change: the gateway is renamed, the HSM gains a manual
	// substitute, a tolerance tightens and a recovery objective improves.
	changed := loadBank(t)
	for i := range changed.Entities {
		if changed.Entities[i].Key == "app-payments-gateway" {
			changed.Entities[i].Name = "Payments gateway v2"
		}
	}
	for i := range changed.Relationships {
		r := &changed.Relationships[i]
		if r.Source == "app-payments-gateway" && r.Target == "app-payments-hsm" {
			failover := importer.Duration(45 * time.Minute)
			r.Substitutability, r.FailoverTime = "manual", &failover
		}
	}
	for i := range changed.ImpactTolerances {
		tol := &changed.ImpactTolerances[i]
		if tol.Service == "svc-outbound-payments" && tol.Metric == "max_duration" {
			tol.Threshold = 7200
		}
	}
	for i := range changed.RecoveryObjectives {
		if changed.RecoveryObjectives[i].Entity == "app-payments-hsm" {
			rto := importer.Duration(4 * time.Hour)
			changed.RecoveryObjectives[i].RTO = &rto
		}
	}

	third := apply(t, st, tenantID, changed)
	if third.Entities.Updated != 1 || third.Relationships.Updated != 1 || third.ImpactTolerances.Updated != 1 ||
		third.RecoveryObjectives.Updated != 1 || third.Entities.Created+third.Relationships.Created != 0 {
		t.Fatalf("third import: %+v", third)
	}
	time.Sleep(25 * time.Millisecond)
	now := time.Now()

	gatewayID := entityIDByKey(t, st, tenantID, "app-payments-gateway")
	hsmID := entityIDByKey(t, st, tenantID, "app-payments-hsm")

	nameAt := func(validAt, knownAt time.Time) string {
		e, ok := project(t, st, tenantID, validAt, knownAt).Entity(gatewayID)
		if !ok {
			return ""
		}
		return e.Name
	}
	cases := []struct {
		name             string
		validAt, knownAt time.Time
		want             string
	}{
		{"now", now, now, "Payments gateway v2"},
		{"the past as known now", afterImport, now, "Payments gateway"},
		{"the past as known then", afterImport, afterImport, "Payments gateway"},
		{"before the first import", beforeImport, now, ""},
		{"now as known before the change", now, afterImport, "Payments gateway"},
	}
	for _, tc := range cases {
		if got := nameAt(tc.validAt, tc.knownAt); got != tc.want {
			t.Errorf("%s: gateway name %q, want %q", tc.name, got, tc.want)
		}
	}

	substitutabilityAt := func(validAt time.Time) string {
		for _, r := range project(t, st, tenantID, validAt, now).Relationships() {
			if r.SourceID == gatewayID && r.TargetID == hsmID && r.Type == "depends_on" {
				return r.Substitutability
			}
		}
		return ""
	}
	if got := substitutabilityAt(afterImport); got != "none" {
		t.Errorf("HSM substitutability before change = %q, want none", got)
	}
	if got := substitutabilityAt(now); got != "manual" {
		t.Errorf("HSM substitutability after change = %q, want manual", got)
	}

	if got := len(project(t, st, tenantID, beforeImport, now).Entities()); got != 0 {
		t.Errorf("%d entities before the first import, want 0", got)
	}

	toleranceAt := func(validAt time.Time) float64 {
		services, err := st.LoadRegistry(context.Background(), tenantID, validAt)
		if err != nil {
			t.Fatal(err)
		}
		for _, svc := range services {
			if svc.ServiceName == "Make a payment" {
				for _, tol := range svc.Tolerances {
					if tol.Metric == "max_duration" {
						return tol.Threshold
					}
				}
			}
		}
		return 0
	}
	if got := toleranceAt(afterImport); got != 14400 {
		t.Errorf("tolerance before change = %v, want 14400", got)
	}
	if got := toleranceAt(now); got != 7200 {
		t.Errorf("tolerance after change = %v, want 7200", got)
	}

	// The audit chain holds one linked entry per import.
	if n := count(t, st, tenantID, `select count(*) from audit_log where action = 'import.apply'`); n != 3 {
		t.Errorf("%d audit entries, want 3", n)
	}
	if broken := count(t, st, tenantID, `
		select count(*) from (
			select prev_hash, lag(hash) over (order by seq) as expected from audit_log
		) c where prev_hash is distinct from expected`); broken != 0 {
		t.Errorf("%d audit entries do not link to the previous hash", broken)
	}
}

func TestCSVImportAndCrossSourceIsolation(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	apply(t, st, tenantID, loadBank(t))

	entities, err := os.Open("../../data/synthetic-bank/entities.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer entities.Close()
	relationships, err := os.Open("../../data/synthetic-bank/relationships.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer relationships.Close()

	doc, err := importer.LoadCSV("synthetic-bank-csv", entities, relationships)
	if err != nil {
		t.Fatal(err)
	}
	result := apply(t, st, tenantID, doc)
	if result.Entities.Created != 3 || result.Relationships.Created != 2 {
		t.Fatalf("csv import: %+v", result)
	}
	if again := apply(t, st, tenantID, doc); again.Changed() {
		t.Fatalf("second csv import changed data: %+v", again)
	}

	// Keys are scoped to their source: this one belongs to the YAML source.
	bad, err := importer.LoadCSV("synthetic-bank-csv", nil,
		strings.NewReader("type,source,target\ndepends_on,app-statement-renderer,app-core-ledger\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Apply(context.Background(), st, tenantID, "test", bad); err == nil ||
		!strings.Contains(err.Error(), `"app-core-ledger" is not a known entity key`) {
		t.Fatalf("cross-source reference: got %v, want unknown key error", err)
	}
}

func TestInvalidImportWritesNothing(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")

	doc, err := importer.LoadYAML(strings.NewReader(`
source: broken
entities:
  - {key: app, kind: application, name: App}
relationships:
  - {type: depends_on, source: app, target: nowhere}
`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Apply(context.Background(), st, tenantID, "test", doc); err == nil {
		t.Fatal("expected an error")
	}
	for _, table := range []string{"entity", "connector", "audit_log"} {
		if n := count(t, st, tenantID, "select count(*) from "+table); n != 0 {
			t.Errorf("%s has %d rows after a failed import, want 0", table, n)
		}
	}
}

func TestTenantIsolationAndLeastPrivilege(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	tenantA := newTenant(t, st, "bank-a")
	tenantB := newTenant(t, st, "bank-b")
	apply(t, st, tenantA, loadBank(t))

	now := time.Now().Add(time.Second)
	if n := len(project(t, st, tenantB, now, now).Entities()); n != 0 {
		t.Fatalf("tenant B sees %d of tenant A's entities", n)
	}
	if _, err := st.CreateTenant(ctx, store.Tenant{Slug: "bank-a", Name: "dup"}); !errors.Is(err, store.ErrTenantExists) {
		t.Errorf("duplicate slug: got %v, want ErrTenantExists", err)
	}
	if _, err := st.GetTenant(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown tenant: got %v, want ErrNotFound", err)
	}

	// The same keys import independently into another tenant.
	if result := apply(t, st, tenantB, loadBank(t)); result.Entities.Unchanged != 0 {
		t.Fatalf("tenant B import matched tenant A data: %+v", result)
	}

	// The application role cannot rewrite history or the audit log.
	denied := []string{
		`update entity_version set name = 'tampered'`,
		`delete from entity_version`,
		`delete from entity`,
		`update audit_log set actor = 'tampered'`,
		`delete from audit_log`,
		`update tenant set name = 'tampered'`,
	}
	for _, sql := range denied {
		err := st.InTenantTx(ctx, tenantA, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, sql)
			return err
		})
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("%q: got %v, want permission denied", sql, err)
		}
	}
}

// tokens maps bearer tokens to principals for API tests.
type tokens map[string]auth.Principal

func (t tokens) Authenticate(_ context.Context, token string) (auth.Principal, error) {
	if p, ok := t[token]; ok {
		return p, nil
	}
	return auth.Principal{}, auth.ErrUnauthenticated
}

const (
	viewerToken   = "viewer"
	editorToken   = "editor"
	approverToken = "approver"
	bothToken     = "both"
	noRoleToken   = "norole"

	pagerDutySecret   = "pagerduty-signing-secret"
	genericHookSecret = "generic-signing-secret"
	devToken          = editorToken
)

var testPrincipals = tokens{
	viewerToken:   {Subject: "vera", Roles: []string{auth.RoleViewer}},
	editorToken:   {Subject: "ed", Email: "ed@haldenvale.example", Roles: []string{auth.RoleEditor}},
	approverToken: {Subject: "ann", Email: "ann@haldenvale.example", Roles: []string{auth.RoleApprover}},
	bothToken:     {Subject: "bo", Roles: []string{auth.RoleEditor, auth.RoleApprover}},
	noRoleToken:   {Subject: "nobody"},
}

type apiClient struct {
	t         *testing.T
	server    *httptest.Server
	discovery *discovery.Service
}

func newAPI(t *testing.T, st *store.Store, tenantID uuid.UUID) apiClient {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	api := httpapi.New(st, tenantID, testPrincipals, httpapi.UIConfig{AuthMode: "dev-token"}, log)
	api.SetIncidentHooks(httpapi.IncidentHooks{PagerDutySecret: pagerDutySecret, GenericSecret: genericHookSecret})
	server := httptest.NewServer(api.Handler())
	t.Cleanup(server.Close)
	return apiClient{t: t, server: server, discovery: api.Discovery()}
}

// do sends a request and decodes a JSON response into out when out is set.
func (c apiClient) do(method, path, token string, body, out any) int {
	c.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		reader = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, c.server.URL+path, reader)
	if err != nil {
		c.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			c.t.Fatalf("decode %s %s: %v", method, path, err)
		}
	}
	return resp.StatusCode
}

func (c apiClient) expect(want int, method, path, token string, body any) {
	c.t.Helper()
	var failure struct {
		Error string `json:"error"`
	}
	var out any
	if want >= 400 {
		out = &failure
	}
	if got := c.do(method, path, token, body, out); got != want {
		c.t.Errorf("%s %s as %q: status %d, want %d", method, path, token, got, want)
	} else if want >= 400 && failure.Error == "" {
		c.t.Errorf("%s %s: error response has no message", method, path)
	}
}

func (c apiClient) registry(serviceID string) store.RegistryEntry {
	c.t.Helper()
	var out struct {
		Services []store.RegistryEntry `json:"services"`
	}
	if got := c.do(http.MethodGet, "/v1/registry", viewerToken, nil, &out); got != http.StatusOK {
		c.t.Fatalf("registry: status %d", got)
	}
	for _, svc := range out.Services {
		if svc.ServiceID == serviceID {
			return svc
		}
	}
	c.t.Fatalf("service %s not in registry", serviceID)
	return store.RegistryEntry{}
}

func TestHTTPAPI(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	apply(t, st, tenantID, loadBank(t))
	time.Sleep(25 * time.Millisecond)

	api := newAPI(t, st, tenantID)
	get := func(path, token string, out any) int {
		t.Helper()
		return api.do(http.MethodGet, path, token, nil, out)
	}

	for path, want := range map[string]int{
		"/healthz":        http.StatusOK,
		"/readyz":         http.StatusOK,
		"/v1/graph":       http.StatusUnauthorized,
		"/v1/entities":    http.StatusUnauthorized,
		"/v1/nonexistent": http.StatusUnauthorized,
	} {
		if got := get(path, "", nil); got != want {
			t.Errorf("GET %s without token: %d, want %d", path, got, want)
		}
	}
	if got := get("/v1/graph", "wrong-token", nil); got != http.StatusUnauthorized {
		t.Errorf("wrong token: %d, want 401", got)
	}

	var services struct {
		Entities []graph.Entity `json:"entities"`
	}
	if got := get("/v1/entities?kind=business_service", devToken, &services); got != http.StatusOK || len(services.Entities) != 5 {
		t.Fatalf("business services: status %d, %d entities, want 200 and 5", got, len(services.Entities))
	}

	var whole struct {
		Entities      []graph.Entity       `json:"entities"`
		Relationships []graph.Relationship `json:"relationships"`
	}
	doc := loadBank(t)
	if got := get("/v1/graph", devToken, &whole); got != http.StatusOK ||
		len(whole.Entities) != len(doc.Entities) || len(whole.Relationships) != len(doc.Relationships) {
		t.Fatalf("graph: status %d, %d entities, %d relationships", got, len(whole.Entities), len(whole.Relationships))
	}

	hsmID := entityIDByKey(t, st, tenantID, "app-payments-hsm")
	type traversal struct {
		Entity  graph.Entity    `json:"entity"`
		Reached []graph.Reached `json:"reached"`
	}

	// Infrastructure-up: which customers are harmed if the HSM fails?
	var harmed traversal
	if got := get("/v1/entities/"+hsmID+"/dependents?kind=customer_segment", devToken, &harmed); got != http.StatusOK {
		t.Fatalf("dependents: status %d", got)
	}
	if harmed.Entity.Name != "Payments HSM" || len(harmed.Reached) != 3 {
		t.Fatalf("HSM dependents: %+v", harmed)
	}
	for _, r := range harmed.Reached {
		if !r.HardPath || r.Depth != 4 {
			t.Errorf("%s: depth %d hard %v, want depth 4 over a hard path", r.Entity.Name, r.Depth, r.HardPath)
		}
	}

	// Customer-down: everything beneath a service, limited by depth.
	paymentsID := entityIDByKey(t, st, tenantID, "svc-outbound-payments")
	var beneath traversal
	if got := get("/v1/entities/"+paymentsID+"/dependencies?max_depth=1", devToken, &beneath); got != http.StatusOK || len(beneath.Reached) != 4 {
		t.Fatalf("dependencies depth 1: status %d, %d reached, want 4", got, len(beneath.Reached))
	}
	for _, r := range beneath.Reached {
		if r.Entity.Kind == "role" {
			t.Error("ownership edge was followed as a dependency")
		}
	}

	var registry struct {
		Services []store.RegistryEntry `json:"services"`
	}
	if got := get("/v1/registry", devToken, &registry); got != http.StatusOK || len(registry.Services) != 5 {
		t.Fatalf("registry: status %d, %d services, want 200 and 5", got, len(registry.Services))
	}
	designated, proposed := 0, 0
	for _, svc := range registry.Services {
		if svc.Designation != nil {
			designated++
			if len(svc.Tolerances) == 0 || len(svc.Gaps) != 0 {
				t.Errorf("%s: %d tolerances in force, gaps %v", svc.ServiceName, len(svc.Tolerances), svc.Gaps)
			}
		}
		if svc.ProposedDesignation != nil {
			proposed++
			if svc.ServiceName != "View balance and transactions" || len(svc.ProposedTolerances) != 1 {
				t.Errorf("unexpected proposal on %s: %+v", svc.ServiceName, svc)
			}
		}
	}
	if designated != 3 || proposed != 1 {
		t.Errorf("%d designated and %d proposed services, want 3 and 1", designated, proposed)
	}

	// Map: the focus, everything above it and everything beneath it.
	var serviceMap struct {
		Nodes         []graph.MapNode      `json:"nodes"`
		Relationships []graph.Relationship `json:"relationships"`
	}
	if got := get("/v1/entities/"+paymentsID+"/map", devToken, &serviceMap); got != http.StatusOK {
		t.Fatalf("map: status %d", got)
	}
	roles := map[string]int{}
	for _, n := range serviceMap.Nodes {
		roles[n.Role]++
	}
	if roles[graph.RoleFocus] != 1 || roles[graph.RoleUpstream] != 3 || roles[graph.RoleDownstream] < 20 {
		t.Errorf("map roles: %v", roles)
	}
	flows := 0
	for _, r := range serviceMap.Relationships {
		if r.Type == "flows_to" {
			flows++
		}
	}
	if flows == 0 {
		t.Error("map has no data-flow relationships")
	}

	var me struct {
		Name  string   `json:"name"`
		Roles []string `json:"roles"`
	}
	if got := get("/v1/me", noRoleToken, &me); got != http.StatusOK || me.Name != "nobody" || len(me.Roles) != 0 {
		t.Errorf("me without roles: status %d, %+v", got, me)
	}
	if got := get("/v1/graph", noRoleToken, nil); got != http.StatusForbidden {
		t.Errorf("graph without a role: %d, want 403", got)
	}
	var config httpapi.UIConfig
	if got := get("/config.json", "", &config); got != http.StatusOK || config.AuthMode != "dev-token" {
		t.Errorf("config: status %d, %+v", got, config)
	}
	var tax store.Taxonomy
	if got := get("/v1/taxonomy", viewerToken, &tax); got != http.StatusOK || len(tax.ToleranceMetrics) != 5 || len(tax.EntityKinds) != 15 {
		t.Errorf("taxonomy: status %d, %+v", got, tax)
	}

	past := url.QueryEscape(time.Now().Add(-time.Hour).Format(time.RFC3339))
	var earlier struct {
		Entities []graph.Entity `json:"entities"`
	}
	if got := get("/v1/entities?valid_at="+past, devToken, &earlier); got != http.StatusOK || len(earlier.Entities) != 0 {
		t.Errorf("an hour ago: status %d, %d entities, want 200 and 0", got, len(earlier.Entities))
	}

	for path, want := range map[string]int{
		"/v1/entities?valid_at=yesterday":                   http.StatusBadRequest,
		"/v1/entities/not-a-uuid":                           http.StatusBadRequest,
		"/v1/entities/" + uuid.NewString():                  http.StatusNotFound,
		"/v1/entities/" + hsmID + "?valid_at=" + past:       http.StatusNotFound,
		"/v1/entities/" + hsmID + "/dependents?max_depth=0": http.StatusBadRequest,
		"/v1/registry?known_at=" + past:                     http.StatusBadRequest,
		"/v1/nonexistent":                                   http.StatusNotFound,
		"/v1/entities/" + hsmID:                             http.StatusOK,
	} {
		if got := get(path, devToken, nil); got != want {
			t.Errorf("GET %s: %d, want %d", path, got, want)
		}
	}
}

func TestDesignationAndToleranceLifecycle(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	apply(t, st, tenantID, loadBank(t))
	api := newAPI(t, st, tenantID)

	mortgageID := entityIDByKey(t, st, tenantID, "svc-mortgage-servicing")
	cooID := entityIDByKey(t, st, tenantID, "role-coo")
	ledgerID := entityIDByKey(t, st, tenantID, "app-core-ledger")
	post := http.MethodPost

	propose := func(token, path string, body map[string]any) string {
		t.Helper()
		var out struct {
			ID string `json:"id"`
		}
		if got := api.do(post, path, token, body, &out); got != http.StatusCreated || out.ID == "" {
			t.Fatalf("POST %s: status %d", path, got)
		}
		return out.ID
	}
	designation := map[string]any{
		"service_id": mortgageID, "rationale": "Missed collections cause arrears.", "accountable_executive_id": cooID,
	}
	tolerance := func(threshold float64) map[string]any {
		return map[string]any{"service_id": mortgageID, "metric": "max_duration", "threshold": threshold, "rationale": "Collections can slip two days."}
	}

	// Role and input checks.
	api.expect(http.StatusForbidden, post, "/v1/designations", viewerToken, designation)
	api.expect(http.StatusForbidden, post, "/v1/designations", approverToken, designation)
	api.expect(http.StatusUnprocessableEntity, post, "/v1/designations", editorToken,
		map[string]any{"service_id": mortgageID, "rationale": "  "})
	api.expect(http.StatusUnprocessableEntity, post, "/v1/designations", editorToken,
		map[string]any{"service_id": ledgerID, "rationale": "Not a business service"})
	api.expect(http.StatusBadRequest, post, "/v1/designations", editorToken,
		map[string]any{"service_id": mortgageID, "rationale": "x", "surprise": true})
	api.expect(http.StatusUnprocessableEntity, post, "/v1/tolerances", editorToken, tolerance(0))
	api.expect(http.StatusUnprocessableEntity, post, "/v1/tolerances", editorToken,
		map[string]any{"service_id": mortgageID, "metric": "vibes", "threshold": 1, "rationale": "x"})

	// A tolerance cannot be approved before the service is designated.
	early := propose(editorToken, "/v1/tolerances", tolerance(172800))
	api.expect(http.StatusConflict, post, "/v1/tolerances/"+early+"/approve", approverToken, nil)

	// Propose, then four eyes on approval.
	designationID := propose(bothToken, "/v1/designations", designation)
	api.expect(http.StatusConflict, post, "/v1/designations", editorToken, designation)
	api.expect(http.StatusForbidden, post, "/v1/designations/"+designationID+"/approve", editorToken, nil)
	api.expect(http.StatusForbidden, post, "/v1/designations/"+designationID+"/approve", bothToken, nil)
	api.expect(http.StatusUnprocessableEntity, post, "/v1/designations/"+designationID+"/reject", approverToken, nil)
	api.expect(http.StatusNotFound, post, "/v1/designations/"+uuid.NewString()+"/approve", approverToken, nil)

	if entry := api.registry(mortgageID); entry.Designation != nil || entry.ProposedDesignation == nil ||
		entry.ProposedDesignation.ProposedBy != "bo" {
		t.Fatalf("before approval: %+v", entry)
	}
	api.expect(http.StatusNoContent, post, "/v1/designations/"+designationID+"/approve", approverToken, map[string]any{"note": "Agreed at committee"})
	api.expect(http.StatusConflict, post, "/v1/designations/"+designationID+"/approve", approverToken, nil)

	entry := api.registry(mortgageID)
	if entry.Designation == nil || entry.ProposedDesignation != nil ||
		*entry.Designation.DecidedBy != "ann@haldenvale.example" ||
		*entry.Designation.AccountableExecutiveName != "Chief Operating Officer" {
		t.Fatalf("after approval: %+v", entry.Designation)
	}
	if len(entry.Gaps) != 1 || entry.Gaps[0] != store.GapNoDurationTolerance {
		t.Errorf("gaps after designation: %v", entry.Gaps)
	}

	// The tolerance can now be approved, which closes the gap.
	api.expect(http.StatusNoContent, post, "/v1/tolerances/"+early+"/approve", approverToken, nil)
	entry = api.registry(mortgageID)
	if len(entry.Tolerances) != 1 || entry.Tolerances[0].Threshold != 172800 || len(entry.Gaps) != 0 {
		t.Fatalf("after tolerance approval: %+v", entry)
	}

	// A new proposal does not displace the tolerance in force until approved.
	tighter := propose(editorToken, "/v1/tolerances", tolerance(86400))
	entry = api.registry(mortgageID)
	if len(entry.Tolerances) != 1 || entry.Tolerances[0].Threshold != 172800 || len(entry.ProposedTolerances) != 1 {
		t.Fatalf("with open proposal: %+v", entry)
	}
	api.expect(http.StatusNoContent, post, "/v1/tolerances/"+tighter+"/reject", approverToken, map[string]any{"note": "Not evidenced"})
	api.expect(http.StatusConflict, post, "/v1/tolerances/"+tighter+"/withdraw", editorToken, nil)

	withdrawn := propose(editorToken, "/v1/tolerances", tolerance(90000))
	api.expect(http.StatusForbidden, post, "/v1/tolerances/"+withdrawn+"/withdraw", approverToken, nil)
	api.expect(http.StatusNoContent, post, "/v1/tolerances/"+withdrawn+"/withdraw", editorToken, nil)

	replacement := propose(editorToken, "/v1/tolerances", tolerance(86400))
	api.expect(http.StatusNoContent, post, "/v1/tolerances/"+replacement+"/approve", approverToken, nil)
	entry = api.registry(mortgageID)
	if len(entry.Tolerances) != 1 || entry.Tolerances[0].Threshold != 86400 || len(entry.ProposedTolerances) != 0 {
		t.Fatalf("after replacement: %+v", entry)
	}

	// Ending needs an approver and only works on a record in force.
	api.expect(http.StatusForbidden, post, "/v1/tolerances/"+replacement+"/end", editorToken, nil)
	api.expect(http.StatusConflict, post, "/v1/tolerances/"+early+"/end", approverToken, nil)
	api.expect(http.StatusNoContent, post, "/v1/designations/"+designationID+"/end", approverToken, nil)
	if entry := api.registry(mortgageID); entry.Designation != nil {
		t.Errorf("designation still in force after end: %+v", entry.Designation)
	}

	// Every write is in the audit log under the caller's name.
	if n := count(t, st, tenantID, `select count(*) from audit_log where actor = 'ann@haldenvale.example' and action like '%.approve'`); n != 3 {
		t.Errorf("%d approvals audited for ann, want 3", n)
	}
	if broken := count(t, st, tenantID, `
		select count(*) from (
			select prev_hash, lag(hash) over (order by seq) as expected from audit_log
		) c where prev_hash is distinct from expected`); broken != 0 {
		t.Errorf("%d audit entries do not link to the previous hash", broken)
	}
}

func TestAttestationWorkflow(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	apply(t, st, tenantID, loadBank(t))
	time.Sleep(25 * time.Millisecond)
	api := newAPI(t, st, tenantID)

	gatewayID := entityIDByKey(t, st, tenantID, "app-payments-gateway")
	type graphBody struct {
		Entities      []graph.Entity       `json:"entities"`
		Relationships []graph.Relationship `json:"relationships"`
	}
	load := func() (graph.Entity, graph.Relationship) {
		t.Helper()
		var g graphBody
		if got := api.do(http.MethodGet, "/v1/graph", viewerToken, nil, &g); got != http.StatusOK {
			t.Fatalf("graph: status %d", got)
		}
		var gateway graph.Entity
		for _, e := range g.Entities {
			if e.ID == gatewayID {
				gateway = e
			}
		}
		for _, r := range g.Relationships {
			if r.SourceID == gatewayID && r.Type == "depends_on" {
				return gateway, r
			}
		}
		t.Fatal("gateway dependency not found")
		return gateway, graph.Relationship{}
	}

	gateway, dependency := load()
	if gateway.Attestation.Status != graph.AttestationUnattested || dependency.Attestation.Status != graph.AttestationUnattested {
		t.Fatalf("fresh import should be unattested: %+v %+v", gateway.Attestation, dependency.Attestation)
	}

	items := []map[string]string{
		{"type": "entity", "version_id": gateway.VersionID},
		{"type": "relationship", "version_id": dependency.VersionID},
	}
	post := http.MethodPost
	api.expect(http.StatusForbidden, post, "/v1/attestations", viewerToken, map[string]any{"items": items})
	api.expect(http.StatusUnprocessableEntity, post, "/v1/attestations", editorToken, map[string]any{"items": []any{}})
	api.expect(http.StatusUnprocessableEntity, post, "/v1/attestations", editorToken, map[string]any{"items": items, "valid_days": 9999})
	api.expect(http.StatusUnprocessableEntity, post, "/v1/attestations", editorToken,
		map[string]any{"items": []map[string]string{{"type": "planet", "version_id": gateway.VersionID}}})
	// A relationship version ID passed as an entity is not a current entity version.
	api.expect(http.StatusConflict, post, "/v1/attestations", editorToken,
		map[string]any{"items": []map[string]string{{"type": "entity", "version_id": dependency.VersionID}}})

	api.expect(http.StatusCreated, post, "/v1/attestations", editorToken, map[string]any{"items": items, "note": "Reviewed with the service owner", "valid_days": 30})
	time.Sleep(25 * time.Millisecond)

	gateway, dependency = load()
	for name, a := range map[string]graph.Attestation{"entity": gateway.Attestation, "relationship": dependency.Attestation} {
		if a.Status != graph.AttestationCurrent || a.AttestedBy == nil || *a.AttestedBy != "ed@haldenvale.example" {
			t.Errorf("%s attestation: %+v", name, a)
		}
		if a.ExpiresAt == nil || time.Until(*a.ExpiresAt) < 29*24*time.Hour || time.Until(*a.ExpiresAt) > 31*24*time.Hour {
			t.Errorf("%s attestation expiry: %v", name, a.ExpiresAt)
		}
	}

	// Looking past the expiry shows the attestation as expired.
	var later graphBody
	future := url.QueryEscape(time.Now().Add(40 * 24 * time.Hour).Format(time.RFC3339))
	api.do(http.MethodGet, "/v1/graph?valid_at="+future, viewerToken, nil, &later)
	for _, e := range later.Entities {
		if e.ID == gatewayID && e.Attestation.Status != graph.AttestationExpired {
			t.Errorf("attestation 40 days on: %+v", e.Attestation)
		}
	}

	// A change creates a new version, which nobody has attested to yet, and
	// the old version can no longer be attested.
	staleVersion := gateway.VersionID
	changed := loadBank(t)
	for i := range changed.Entities {
		if changed.Entities[i].Key == "app-payments-gateway" {
			changed.Entities[i].Name = "Payments gateway v2"
		}
	}
	apply(t, st, tenantID, changed)
	time.Sleep(25 * time.Millisecond)

	gateway, dependency = load()
	if gateway.Attestation.Status != graph.AttestationUnattested || gateway.VersionID == staleVersion {
		t.Errorf("changed entity should need attesting again: %+v", gateway)
	}
	if dependency.Attestation.Status != graph.AttestationCurrent {
		t.Errorf("unchanged relationship lost its attestation: %+v", dependency.Attestation)
	}
	api.expect(http.StatusConflict, post, "/v1/attestations", editorToken,
		map[string]any{"items": []map[string]string{{"type": "entity", "version_id": staleVersion}}})
}
