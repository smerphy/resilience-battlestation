package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/smerphy/resilience-battlestation/internal/report"
	"github.com/smerphy/resilience-battlestation/internal/simulation"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

type scenarioList struct {
	Scenarios []struct {
		store.Scenario
		Entities        []struct{ Name string } `json:"entities"`
		MissingEntities int                     `json:"missing_entities"`
	} `json:"scenarios"`
}

type simulated struct {
	ValidAt time.Time         `json:"valid_at"`
	Result  simulation.Result `json:"result"`
}

func outcomeFor(t *testing.T, r simulation.Result, service string) simulation.Outcome {
	t.Helper()
	for _, o := range r.Outcomes {
		if o.ServiceName == service {
			return o
		}
	}
	t.Fatalf("no outcome for %s", service)
	return simulation.Outcome{}
}

func TestScenarioTestingAndRemediation(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	doc := loadBank(t)
	if result := apply(t, st, tenantID, doc); result.Scenarios.Created != 6 {
		t.Fatalf("scenarios imported: %+v", result.Scenarios)
	}
	// Importing again changes nothing; a changed scenario gets a new revision.
	doc.Scenarios[0].Description += " Revised."
	if result := apply(t, st, tenantID, doc); result.Scenarios.Updated != 1 || result.Scenarios.Unchanged != 5 {
		t.Fatalf("scenarios re-imported: %+v", result.Scenarios)
	}
	api := newAPI(t, st, tenantID)
	post := http.MethodPost

	var library scenarioList
	if status := api.do(http.MethodGet, "/v1/scenarios", viewerToken, nil, &library); status != http.StatusOK || len(library.Scenarios) != 6 {
		t.Fatalf("list scenarios: status %d, %d scenarios", status, len(library.Scenarios))
	}
	ids := map[string]string{}
	for _, sc := range library.Scenarios {
		ids[sc.Name] = sc.ID
		if len(sc.Entities) == 0 || sc.MissingEntities != 0 || sc.LastTest != nil {
			t.Errorf("scenario %s: %+v", sc.Name, sc)
		}
		if sc.Name == doc.Scenarios[0].Name && sc.Revision != 2 {
			t.Errorf("revised scenario has revision %d", sc.Revision)
		}
	}
	cloud := "/v1/scenarios/" + ids["Stratus Cloud regional outage"]

	// A dry run records nothing and is open to viewers.
	api.expect(http.StatusUnauthorized, post, cloud+"/simulate", "", nil)
	api.expect(http.StatusForbidden, post, cloud+"/simulate", noRoleToken, nil)
	var sim simulated
	if status := api.do(post, cloud+"/simulate", viewerToken, nil, &sim); status != http.StatusOK {
		t.Fatalf("simulate: status %d", status)
	}
	cards := outcomeFor(t, sim.Result, "Pay by debit card")
	if cards.Status != simulation.StatusBreach || *cards.DisruptionSeconds != 4*3600 || *cards.ToleranceSeconds != 2*3600 ||
		cards.Path[len(cards.Path)-1].Name != "Stratus Cloud" || len(cards.CustomerSegments) == 0 {
		t.Errorf("card payments: %+v", cards)
	}
	// Both clusters share the provider, so the gateway cannot fail over.
	pay := outcomeFor(t, sim.Result, "Make a payment")
	if pay.Status != simulation.StatusWithinTolerance || *pay.DisruptionSeconds != 4*3600 ||
		!strings.Contains(strings.Join(pay.Notes, " "), "nothing to fail over to") {
		t.Errorf("payments: %+v", pay)
	}
	if got := outcomeFor(t, sim.Result, "Withdraw cash").Status; got != simulation.StatusDegraded {
		t.Errorf("cash: %s", got)
	}
	if n := count(t, st, tenantID, `select count(*) from scenario_test`); n != 0 {
		t.Fatalf("dry run recorded %d tests", n)
	}
	// Before the map existed the scenario touches nothing.
	var early simulated
	api.do(post, cloud+"/simulate?valid_at=2020-01-01T00:00:00Z", viewerToken, nil, &early)
	if len(early.Result.Outcomes) != 0 || len(early.Result.Failed) != 0 {
		t.Errorf("simulation before the data existed: %+v", early.Result)
	}

	// Recording a test.
	api.expect(http.StatusForbidden, post, cloud+"/tests", viewerToken, nil)
	api.expect(http.StatusUnprocessableEntity, post, cloud+"/tests", editorToken, map[string]any{"test_type": "seance"})
	api.expect(http.StatusUnprocessableEntity, post, cloud+"/tests", editorToken, map[string]any{"test_type": "desktop_exercise"})
	var recorded struct {
		ID          string `json:"id"`
		WorstStatus string `json:"worst_status"`
	}
	if status := api.do(post, cloud+"/tests", editorToken, nil, &recorded); status != http.StatusCreated || recorded.WorstStatus != simulation.StatusBreach {
		t.Fatalf("record test: status %d, %+v", status, recorded)
	}
	var exercise struct {
		ID string `json:"id"`
	}
	hsm := "/v1/scenarios/" + ids["Payments HSM hardware failure"]
	if status := api.do(post, hsm+"/tests", editorToken, map[string]any{
		"test_type": "desktop_exercise", "notes": "Walked through with payments operations.", "evidence_uri": "https://evidence.haldenvale.example/x",
	}, &exercise); status != http.StatusCreated {
		t.Fatalf("record exercise: status %d", status)
	}
	var test store.ScenarioTest
	if status := api.do(http.MethodGet, "/v1/scenario-tests/"+recorded.ID, viewerToken, nil, &test); status != http.StatusOK {
		t.Fatalf("get test: status %d", status)
	}
	var stored simulation.Result
	var snapshot struct {
		Name     string
		Revision int
		Entities []struct{ Name string }
	}
	if err := json.Unmarshal(test.Result, &stored); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(test.Scenario, &snapshot); err != nil {
		t.Fatal(err)
	}
	if test.TestType != "simulation" || test.PerformedBy != "ed@haldenvale.example" || len(stored.Outcomes) != 3 ||
		snapshot.Name != "Stratus Cloud regional outage" || snapshot.Entities[0].Name != "Stratus Cloud" {
		t.Errorf("test record: %+v, snapshot %+v", test.ScenarioTestSummary, snapshot)
	}
	var tests struct {
		Tests []store.ScenarioTest `json:"tests"`
	}
	api.do(http.MethodGet, "/v1/scenario-tests?scenario_id="+ids["Stratus Cloud regional outage"], viewerToken, nil, &tests)
	if len(tests.Tests) != 1 {
		t.Errorf("tests for one scenario = %d", len(tests.Tests))
	}
	api.expect(http.StatusNotFound, http.MethodGet, "/v1/scenario-tests/"+ids["Card processor outage"], viewerToken, nil)
	// A test record is evidence and cannot be altered, even by the application's own role.
	err := st.InTenantTx(t.Context(), tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), `update scenario_test set notes = 'tampered'`)
		return err
	})
	if err == nil {
		t.Error("a scenario test record was changed")
	}

	// Creating, changing and archiving scenarios.
	ledger := entityIDByKey(t, st, tenantID, "app-core-ledger")
	body := map[string]any{"name": "Ledger outage", "category": "technology_failure", "entity_ids": []string{ledger, ledger}, "assumed_outage_seconds": 3600}
	api.expect(http.StatusForbidden, post, "/v1/scenarios", viewerToken, body)
	for _, bad := range []map[string]any{
		{"name": " ", "category": "other", "entity_ids": []string{ledger}},
		{"name": "x", "category": "alien_invasion", "entity_ids": []string{ledger}},
		{"name": "x", "category": "other", "entity_ids": []string{}},
		{"name": "x", "category": "other", "entity_ids": []string{uuid.NewString()}},
		{"name": "x", "category": "other", "entity_ids": []string{ledger}, "assumed_outage_seconds": 0},
	} {
		api.expect(http.StatusUnprocessableEntity, post, "/v1/scenarios", editorToken, bad)
	}
	var created struct {
		ID string `json:"id"`
	}
	if status := api.do(post, "/v1/scenarios", editorToken, body, &created); status != http.StatusCreated {
		t.Fatalf("create scenario: status %d", status)
	}
	api.expect(http.StatusConflict, post, "/v1/scenarios", editorToken, body)
	own := "/v1/scenarios/" + created.ID
	api.do(post, own+"/simulate", viewerToken, nil, &sim)
	if got := outcomeFor(t, sim.Result, "Make a payment"); got.Status != simulation.StatusWithinTolerance || *got.DisruptionSeconds != 3600 {
		t.Errorf("one-hour ledger outage: %+v", got)
	}
	body["assumed_outage_seconds"] = 5 * 3600
	api.expect(http.StatusNoContent, http.MethodPut, own, editorToken, body)
	api.do(post, own+"/simulate", viewerToken, nil, &sim)
	if got := outcomeFor(t, sim.Result, "Make a payment"); got.Status != simulation.StatusBreach {
		t.Errorf("five-hour ledger outage: %+v", got)
	}
	api.expect(http.StatusNoContent, post, own+"/archive", editorToken, nil)
	api.expect(http.StatusNotFound, post, own+"/archive", editorToken, nil)
	api.expect(http.StatusNotFound, http.MethodPut, own, editorToken, body)
	api.expect(http.StatusConflict, post, own+"/tests", editorToken, nil)
	api.do(http.MethodGet, "/v1/scenarios", viewerToken, nil, &library)
	if len(library.Scenarios) != 6 {
		t.Errorf("active scenarios after archiving = %d", len(library.Scenarios))
	}
	api.do(http.MethodGet, "/v1/scenarios?include_archived=true", viewerToken, nil, &library)
	if len(library.Scenarios) != 7 {
		t.Errorf("all scenarios = %d", len(library.Scenarios))
	}

	// Remediation: an action against the breach, and one against a vulnerability.
	cardsID := entityIDByKey(t, st, tenantID, "svc-card-payments")
	action := map[string]any{
		"subject_type": "scenario_test", "subject_ref": recorded.ID, "service_id": cardsID,
		"title": "Move stand-in authorisation off the shared cloud region", "owner": "Head of Cards", "due_date": "2027-03-31",
	}
	api.expect(http.StatusForbidden, post, "/v1/remediations", viewerToken, action)
	for field, value := range map[string]any{
		"owner": " ", "due_date": "next week", "subject_ref": uuid.NewString(), "subject_type": "hunch", "service_id": ledger, "title": "",
	} {
		bad := map[string]any{}
		for k, v := range action {
			bad[k] = v
		}
		bad[field] = value
		api.expect(http.StatusUnprocessableEntity, post, "/v1/remediations", editorToken, bad)
	}
	var first, second struct {
		ID string `json:"id"`
	}
	if status := api.do(post, "/v1/remediations", bothToken, action, &first); status != http.StatusCreated {
		t.Fatalf("create remediation: status %d", status)
	}
	var analysed analysisResponse
	api.do(http.MethodGet, "/v1/analysis", viewerToken, nil, &analysed)
	finding := analysed.Findings[0]
	if status := api.do(post, "/v1/remediations", editorToken, map[string]any{
		"subject_type": "vulnerability", "subject_ref": finding.ID, "subject_title": finding.Title,
		"title": "Rehearse mainframe recovery to four hours", "owner": "Head of Mainframe", "due_date": "2020-01-31",
	}, &second); status != http.StatusCreated {
		t.Fatalf("create second remediation: status %d", status)
	}

	patch := http.MethodPatch
	api.expect(http.StatusNoContent, patch, "/v1/remediations/"+first.ID, editorToken, map[string]any{"status": "in_progress", "status_note": "Design agreed."})
	api.expect(http.StatusUnprocessableEntity, patch, "/v1/remediations/"+first.ID, editorToken, map[string]any{"status": "abandoned"})
	api.expect(http.StatusNotFound, patch, "/v1/remediations/"+uuid.NewString(), editorToken, map[string]any{"status": "done"})
	// Accepting a risk needs an approver, a reason, and someone other than whoever raised it.
	accept := map[string]any{"status": "risk_accepted", "status_note": "Cost outweighs the exposure until the platform is replaced."}
	api.expect(http.StatusForbidden, patch, "/v1/remediations/"+second.ID, editorToken, accept)
	api.expect(http.StatusUnprocessableEntity, patch, "/v1/remediations/"+second.ID, bothToken, map[string]any{"status": "risk_accepted"})
	api.expect(http.StatusForbidden, patch, "/v1/remediations/"+first.ID, bothToken, accept)
	// An approver who is not an editor decides on the risk and nothing else.
	api.expect(http.StatusForbidden, patch, "/v1/remediations/"+second.ID, viewerToken, map[string]any{"status": "done"})
	api.expect(http.StatusForbidden, patch, "/v1/remediations/"+second.ID, approverToken, map[string]any{"status": "done"})
	api.expect(http.StatusForbidden, patch, "/v1/remediations/"+second.ID, approverToken, map[string]any{"status": "risk_accepted", "status_note": "x", "owner": "Someone else"})
	api.expect(http.StatusNoContent, patch, "/v1/remediations/"+second.ID, approverToken, accept)
	api.expect(http.StatusForbidden, patch, "/v1/remediations/"+second.ID, editorToken, map[string]any{"status": "open"})

	var actions struct {
		Remediations []store.Remediation `json:"remediations"`
	}
	api.do(http.MethodGet, "/v1/remediations", viewerToken, nil, &actions)
	if len(actions.Remediations) != 2 {
		t.Fatalf("remediations = %d", len(actions.Remediations))
	}
	open, closed := actions.Remediations[0], actions.Remediations[1]
	if open.ID != first.ID || open.Status != "in_progress" || open.SubjectTitle != "Stratus Cloud regional outage" ||
		open.ServiceName == nil || *open.ServiceName != "Pay by debit card" || open.Overdue || open.CreatedBy != "bo" {
		t.Errorf("open action: %+v", open)
	}
	if closed.Status != "risk_accepted" || closed.ClosedAt == nil || closed.Overdue || closed.UpdatedBy != "ann@haldenvale.example" {
		t.Errorf("closed action: %+v", closed)
	}
	// Reopening makes its passed due date count again.
	api.expect(http.StatusNoContent, patch, "/v1/remediations/"+second.ID, bothToken, map[string]any{"status": "open", "due_date": "2020-02-29"})
	api.do(http.MethodGet, "/v1/remediations", viewerToken, nil, &actions)
	if reopened := actions.Remediations[0]; reopened.ID != second.ID || !reopened.Overdue || reopened.ClosedAt != nil || reopened.DueDate != "2020-02-29" {
		t.Errorf("reopened action: %+v", reopened)
	}

	// The self-assessment reports the tests and the actions.
	var assessment report.Assessment
	if status := api.do(post, "/v1/self-assessment?format=json", viewerToken, nil, &assessment); status != http.StatusOK {
		t.Fatalf("self-assessment: status %d", status)
	}
	if len(assessment.Scenarios) != 6 || assessment.OpenActions != 2 || assessment.OverdueActions != 1 ||
		assessment.WithoutAction != len(assessment.Findings)-1 {
		t.Errorf("assessment: %d scenarios, %d open, %d overdue, %d without action of %d",
			len(assessment.Scenarios), assessment.OpenActions, assessment.OverdueActions, assessment.WithoutAction, len(assessment.Findings))
	}
	tested := 0
	for _, section := range assessment.Scenarios {
		if !section.Tested {
			continue
		}
		tested++
		if section.Name == "Stratus Cloud regional outage" && (len(section.Outcomes) != 3 || len(section.Actions) != 1 || section.WorstStatus != "breach") {
			t.Errorf("cloud scenario section: %+v", section)
		}
	}
	if tested != 2 {
		t.Errorf("tested scenarios in the assessment = %d", tested)
	}
	req, _ := http.NewRequest(post, api.server.URL+"/v1/self-assessment", nil)
	req.Header.Set("Authorization", "Bearer "+viewerToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	for _, want := range []string{
		"5. Scenario testing", "Breaches tolerance: down for 4 h against 2 h", "this scenario has not been tested",
		"Walked through with payments operations.", "Move stand-in authorisation off the shared cloud region",
		"Rehearse mainframe recovery to four hours", "Open, overdue", "nothing to fail over to",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("export does not mention %q", want)
		}
	}

	for action, want := range map[string]int{"scenario.test": 2, "scenario.create": 1, "scenario.update": 1, "scenario.archive": 1,
		"remediation.create": 2, "remediation.update": 3} {
		if n := count(t, st, tenantID, `select count(*) from audit_log where action = '`+action+`'`); n != want {
			t.Errorf("audit entries for %s = %d, want %d", action, n, want)
		}
	}
}
