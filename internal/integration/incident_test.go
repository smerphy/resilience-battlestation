package integration

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/smerphy/resilience-battlestation/internal/incident"
	"github.com/smerphy/resilience-battlestation/internal/report"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

type incidentView struct {
	store.IncidentDetail
	Position  incident.Position `json:"position"`
	Deadlines struct {
		InitialDueAt  *time.Time `json:"initial_due_at"`
		InitialSentAt *time.Time `json:"initial_sent_at"`
		FinalDueAt    *time.Time `json:"final_due_at"`
	} `json:"deadlines"`
}

func (v incidentView) clock(t *testing.T, service string) incident.Clock {
	t.Helper()
	for _, c := range v.Position.Clocks {
		if c.ServiceName == service {
			return c
		}
	}
	t.Fatalf("no clock for %s in %+v", service, v.Position.Clocks)
	return incident.Clock{}
}

// near allows for the seconds a test takes to run.
func near(got, want float64) bool { return got >= want-1 && got <= want+30 }

// hook posts a signed webhook body and returns the status and result.
func (c apiClient) hook(path, header, prefix, secret string, body any) (int, store.ExternalIncidentResult) {
	c.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		c.t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, c.server.URL+path, strings.NewReader(string(raw)))
	if secret != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(raw)
		req.Header.Set(header, "v0=ignored, "+prefix+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	var result store.ExternalIncidentResult
	payload, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(payload, &result)
	return resp.StatusCode, result
}

func TestIncidents(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	apply(t, st, tenantID, loadBank(t))
	api := newAPI(t, st, tenantID)
	post, get := http.MethodPost, http.MethodGet
	ledger := entityIDByKey(t, st, tenantID, "app-core-ledger")
	payments := entityIDByKey(t, st, tenantID, "svc-outbound-payments")
	cards := entityIDByKey(t, st, tenantID, "svc-card-payments")
	now := time.Now()
	ago := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339) }

	// Opening an incident.
	body := map[string]any{"title": "Core ledger unavailable", "severity": "sev1", "started_at": ago(3 * time.Hour), "entity_ids": []string{ledger}}
	api.expect(http.StatusForbidden, post, "/v1/incidents", viewerToken, body)
	for _, bad := range []map[string]any{
		{"title": " "},
		{"title": "x", "severity": "sev9"},
		{"title": "x", "started_at": now.Add(time.Hour).Format(time.RFC3339)},
		{"title": "x", "entity_ids": []string{uuid.NewString()}},
	} {
		api.expect(http.StatusUnprocessableEntity, post, "/v1/incidents", editorToken, bad)
	}
	var created struct {
		ID string `json:"id"`
	}
	if status := api.do(post, "/v1/incidents", editorToken, body, &created); status != http.StatusCreated {
		t.Fatalf("create incident: status %d", status)
	}
	inc := "/v1/incidents/" + created.ID

	// Before anyone confirms anything, the map predicts who is affected and
	// times it from the start of the incident: 3 of 4 hours for payments.
	var view incidentView
	if status := api.do(get, inc, viewerToken, nil, &view); status != http.StatusOK {
		t.Fatalf("get incident: status %d", status)
	}
	pay := view.clock(t, "Make a payment")
	if pay.Confirmed || pay.State != incident.StateApproaching || !pay.Ongoing || !near(pay.ElapsedSeconds, 3*3600) ||
		*pay.ToleranceSeconds != 4*3600 || pay.Path[len(pay.Path)-1].Name != "Core banking ledger" || len(pay.CustomerSegments) == 0 {
		t.Errorf("predicted payments clock: %+v", pay)
	}
	if c := view.clock(t, "Pay by debit card"); c.Confirmed || c.State != incident.StateDegraded {
		t.Errorf("predicted cards clock: %+v", c)
	}
	if view.Position.Worst != "" || view.Position.WorstPredicted != incident.StateApproaching || len(view.Entities) != 1 || len(view.Events) != 1 {
		t.Errorf("new incident: worst %q, predicted %q, %d entities, %d events",
			view.Position.Worst, view.Position.WorstPredicted, len(view.Entities), len(view.Events))
	}

	// Confirming impact.
	impact := func(service string) string { return inc + "/services/" + service + "/impact" }
	restore := func(service string) string { return inc + "/services/" + service + "/restore" }
	api.expect(http.StatusForbidden, post, impact(payments), viewerToken, map[string]any{"level": "disrupted"})
	api.expect(http.StatusUnprocessableEntity, post, impact(payments), editorToken, map[string]any{"level": "on fire"})
	api.expect(http.StatusUnprocessableEntity, post, impact(payments), editorToken, map[string]any{"level": "disrupted", "at": "yesterday"})
	api.expect(http.StatusUnprocessableEntity, post, impact(payments), editorToken, map[string]any{"level": "disrupted", "at": now.Add(time.Hour).Format(time.RFC3339)})
	api.expect(http.StatusUnprocessableEntity, post, impact(ledger), editorToken, map[string]any{"level": "disrupted"})
	api.expect(http.StatusConflict, post, restore(payments), editorToken, nil)
	api.expect(http.StatusNoContent, post, impact(payments), editorToken, map[string]any{"level": "disrupted", "at": ago(3 * time.Hour), "note": "Faster Payments failing."})
	api.expect(http.StatusConflict, post, impact(payments), editorToken, map[string]any{"level": "disrupted"})
	// Cards: degraded for an hour, then down for an hour so far.
	api.expect(http.StatusNoContent, post, impact(cards), editorToken, map[string]any{"level": "degraded", "at": ago(2 * time.Hour)})
	api.expect(http.StatusUnprocessableEntity, post, impact(cards), editorToken, map[string]any{"level": "disrupted", "at": ago(150 * time.Minute)})
	api.expect(http.StatusNoContent, post, impact(cards), editorToken, map[string]any{"level": "disrupted", "at": ago(time.Hour)})

	api.do(get, inc, viewerToken, nil, &view)
	pay = view.clock(t, "Make a payment")
	if !pay.Confirmed || pay.State != incident.StateApproaching || !near(*pay.RemainingSeconds, 3600-30) ||
		pay.BreachAt == nil || pay.BreachAt.Sub(now.Add(time.Hour)).Abs() > time.Minute {
		t.Errorf("confirmed payments clock: %+v", pay)
	}
	if c := view.clock(t, "Pay by debit card"); !c.Confirmed || c.State != incident.StateWithin || !near(c.ElapsedSeconds, 3600) || !c.Ongoing {
		t.Errorf("confirmed cards clock: %+v", c)
	}
	if len(view.Impacts) != 3 || view.Position.Worst != incident.StateApproaching {
		t.Errorf("impacts = %d, worst %q", len(view.Impacts), view.Position.Worst)
	}

	// What is failing can be corrected.
	hsm := entityIDByKey(t, st, tenantID, "app-payments-hsm")
	api.expect(http.StatusNoContent, post, inc+"/entities", editorToken, map[string]any{"entity_id": hsm})
	api.expect(http.StatusConflict, post, inc+"/entities", editorToken, map[string]any{"entity_id": hsm})
	api.expect(http.StatusUnprocessableEntity, post, inc+"/entities", editorToken, map[string]any{"entity_id": "hsm"})
	api.expect(http.StatusNoContent, http.MethodDelete, inc+"/entities/"+hsm, editorToken, nil)
	api.expect(http.StatusNotFound, http.MethodDelete, inc+"/entities/"+hsm, editorToken, nil)

	// The reporting decision starts the clock for the initial report.
	api.expect(http.StatusUnprocessableEntity, post, inc+"/reportability", editorToken, map[string]any{"decision": "reportable"})
	api.expect(http.StatusUnprocessableEntity, post, inc+"/reportability", editorToken, map[string]any{"decision": "maybe", "note": "x"})
	api.expect(http.StatusNoContent, post, inc+"/reportability", editorToken, map[string]any{"decision": "reportable", "note": "Payments unavailable to all retail customers."})
	api.expect(http.StatusUnprocessableEntity, post, inc+"/notes", editorToken, map[string]any{"text": " "})
	api.expect(http.StatusNoContent, post, inc+"/notes", editorToken, map[string]any{"text": "Failing over the ledger to the secondary site."})

	// Drafting the initial notification.
	api.expect(http.StatusUnprocessableEntity, post, inc+"/notifications", editorToken, map[string]any{"phase": "weekly"})
	api.expect(http.StatusForbidden, post, inc+"/notifications", viewerToken, map[string]any{"phase": "initial"})
	var draft struct {
		ID      string `json:"id"`
		Content string `json:"content"`
	}
	if status := api.do(post, inc+"/notifications", editorToken, map[string]any{"phase": "initial"}, &draft); status != http.StatusCreated {
		t.Fatalf("draft notification: status %d", status)
	}
	for _, want := range []string{
		"INITIAL PHASE", "halden-vale", "Core ledger unavailable", "Make a payment: disrupted for 3 hours",
		"that would be breached at", "Pay by debit card: disrupted for 1 hour", "Customers who use it: Retail customers",
		"- Core banking ledger (application)", "Failing over the ledger to the secondary site.",
		"Initial phase due by:", "Payments unavailable to all retail customers.", "[TO COMPLETE: number of customers",
	} {
		if !strings.Contains(draft.Content, want) {
			t.Errorf("initial draft does not mention %q", want)
		}
	}
	if strings.Contains(draft.Content, "ROOT CAUSE") || strings.Contains(draft.Content, "Payments HSM") {
		t.Error("initial draft has final-phase content or a removed entity")
	}
	sent := inc + "/notifications/" + draft.ID + "/sent"
	api.expect(http.StatusUnprocessableEntity, post, sent, editorToken, map[string]any{"sent_to": ""})
	api.expect(http.StatusNoContent, post, sent, editorToken, map[string]any{"sent_to": "FCA and PRA supervisors"})
	api.expect(http.StatusConflict, post, sent, editorToken, map[string]any{"sent_to": "FCA"})
	api.expect(http.StatusNotFound, post, inc+"/notifications/"+uuid.NewString()+"/sent", editorToken, map[string]any{"sent_to": "FCA"})

	api.do(get, inc, viewerToken, nil, &view)
	due := view.ReportabilityDecidedAt.Add(24 * time.Hour)
	if view.Deadlines.InitialDueAt == nil || !view.Deadlines.InitialDueAt.Equal(due) || view.Deadlines.InitialSentAt == nil ||
		view.Deadlines.FinalDueAt != nil || len(view.Notifications) != 1 || view.Notifications[0].SentTo == nil {
		t.Errorf("deadlines: %+v, notifications %d", view.Deadlines, len(view.Notifications))
	}
	// Repeating the decision does not move the deadline.
	api.expect(http.StatusNoContent, post, inc+"/reportability", editorToken, map[string]any{"decision": "reportable", "note": "Confirmed with compliance."})
	var again incidentView
	api.do(get, inc, viewerToken, nil, &again)
	if !again.ReportabilityDecidedAt.Equal(*view.ReportabilityDecidedAt) || again.ReportabilityNote != "Confirmed with compliance." {
		t.Errorf("repeated decision moved the deadline: %v to %v", view.ReportabilityDecidedAt, again.ReportabilityDecidedAt)
	}

	// Resolving needs every service restored first.
	api.expect(http.StatusConflict, post, inc+"/resolve", editorToken, nil)
	api.expect(http.StatusUnprocessableEntity, post, restore(payments), editorToken, map[string]any{"at": ago(4 * time.Hour)})
	api.expect(http.StatusNoContent, post, restore(payments), editorToken, map[string]any{"at": ago(10 * time.Minute)})
	api.expect(http.StatusNoContent, post, restore(cards), editorToken, nil)
	api.expect(http.StatusUnprocessableEntity, post, inc+"/resolve", editorToken, map[string]any{"at": ago(time.Hour)})
	api.expect(http.StatusNoContent, post, inc+"/resolve", editorToken, nil)
	api.expect(http.StatusConflict, post, inc+"/resolve", editorToken, nil)
	api.expect(http.StatusConflict, post, impact(payments), editorToken, map[string]any{"level": "disrupted"})
	api.expect(http.StatusConflict, post, inc+"/entities", editorToken, map[string]any{"entity_id": hsm})

	api.do(get, inc, viewerToken, nil, &view)
	pay = view.clock(t, "Make a payment")
	if view.Status != store.IncidentResolved || pay.Ongoing || pay.State != incident.StateWithin || !near(pay.ElapsedSeconds, 170*60) ||
		pay.RestoredAt == nil || view.Deadlines.FinalDueAt == nil ||
		!view.Deadlines.FinalDueAt.Equal(incident.AddWorkingDays(*view.ResolvedAt, 30)) {
		t.Errorf("resolved incident: status %s, payments %+v, deadlines %+v", view.Status, pay, view.Deadlines)
	}
	// The position is kept as it was, whatever the map says later.
	stored := count(t, st, tenantID, `select count(*) from incident where final_position -> 'clocks' -> 0 ->> 'service_name' is not null`)
	if stored != 1 {
		t.Error("the tolerance position was not stored on resolution")
	}

	// Disruption recurs: reopen, then resolve again.
	api.expect(http.StatusUnprocessableEntity, post, inc+"/reopen", editorToken, nil)
	api.expect(http.StatusNoContent, post, inc+"/reopen", editorToken, map[string]any{"note": "Payments failing again."})
	api.expect(http.StatusConflict, post, inc+"/close", editorToken, map[string]any{"root_cause": "x", "lessons": "y"})
	api.expect(http.StatusNoContent, post, inc+"/resolve", editorToken, nil)

	// Remediation and closure.
	var action struct {
		ID string `json:"id"`
	}
	if status := api.do(post, "/v1/remediations", editorToken, map[string]any{
		"subject_type": "incident", "subject_ref": created.ID, "service_id": payments,
		"title": "Automate ledger failover", "owner": "Head of Mainframe", "due_date": "2027-06-30",
	}, &action); status != http.StatusCreated {
		t.Fatalf("create remediation for incident: status %d", status)
	}
	api.expect(http.StatusUnprocessableEntity, post, "/v1/remediations", editorToken, map[string]any{
		"subject_type": "incident", "subject_ref": uuid.NewString(), "title": "x", "owner": "y", "due_date": "2027-06-30",
	})
	api.expect(http.StatusUnprocessableEntity, post, inc+"/close", editorToken, map[string]any{"root_cause": "Disk controller fault."})
	api.expect(http.StatusNoContent, post, inc+"/close", editorToken, map[string]any{
		"root_cause": "Disk controller fault on the primary ledger host.", "lessons": "Manual failover took too long; automate it.",
	})
	for _, path := range []string{"/notes", "/reopen", "/reportability", "/close"} {
		api.expect(http.StatusConflict, post, inc+path, editorToken, map[string]any{
			"text": "x", "note": "x", "decision": "not_reportable", "root_cause": "x", "lessons": "y",
		})
	}
	api.expect(http.StatusConflict, http.MethodPatch, inc, editorToken, map[string]any{"title": "Renamed"})

	// The final draft carries the review.
	api.do(post, inc+"/notifications", editorToken, map[string]any{"phase": "final"}, &draft)
	for _, want := range []string{
		"FINAL PHASE", "Disk controller fault on the primary ledger host.", "Manual failover took too long",
		"Automate ledger failover. Owner: Head of Mainframe. Due: 2027-06-30. Status: open.", "Final phase due by:",
		"Within its impact tolerance of 4 hours.",
	} {
		if !strings.Contains(draft.Content, want) {
			t.Errorf("final draft does not mention %q", want)
		}
	}
	// The timeline cannot be rewritten, even by the application's own role.
	err := st.InTenantTx(t.Context(), tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), `update incident_event set actor = 'someone else'`)
		return err
	})
	if err == nil {
		t.Error("an incident timeline entry was changed")
	}
	err = st.InTenantTx(t.Context(), tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), `update incident_notification set content = 'rewritten'`)
		return err
	})
	if err == nil {
		t.Error("a notification draft was changed")
	}

	// A breach: an incident five hours old that nobody has confirmed still shows it.
	var old struct {
		ID string `json:"id"`
	}
	api.do(post, "/v1/incidents", editorToken, map[string]any{"title": "Ledger database corrupt", "started_at": ago(5 * time.Hour), "entity_ids": []string{ledger}}, &old)
	api.expect(http.StatusNoContent, post, "/v1/incidents/"+old.ID+"/services/"+payments+"/impact", editorToken, map[string]any{"level": "disrupted", "at": ago(5 * time.Hour)})
	api.do(get, "/v1/incidents/"+old.ID, viewerToken, nil, &view)
	pay = view.clock(t, "Make a payment")
	if pay.State != incident.StateBreached || *pay.RemainingSeconds > -3500 || pay.BreachAt.Sub(now.Add(-time.Hour)).Abs() > time.Minute {
		t.Errorf("breached clock: %+v", pay)
	}
	api.expect(http.StatusNoContent, http.MethodPatch, "/v1/incidents/"+old.ID, editorToken, map[string]any{"title": "Ledger database corrupt", "severity": "sev2"})

	var list struct {
		Incidents []struct {
			store.Incident
			Position incident.Position `json:"position"`
		} `json:"incidents"`
	}
	api.expect(http.StatusUnprocessableEntity, get, "/v1/incidents?status=pending", viewerToken, nil)
	api.do(get, "/v1/incidents?status=open", viewerToken, nil, &list)
	if len(list.Incidents) != 1 || list.Incidents[0].Position.Worst != incident.StateBreached || list.Incidents[0].Severity != "sev2" {
		t.Errorf("open incidents: %+v", list.Incidents)
	}
	api.do(get, "/v1/incidents", viewerToken, nil, &list)
	if len(list.Incidents) != 2 || list.Incidents[1].Status != store.IncidentClosed || len(list.Incidents[1].Position.Clocks) == 0 {
		t.Errorf("all incidents: %d", len(list.Incidents))
	}

	// The self-assessment reports incidents and what was learned.
	var assessment report.Assessment
	api.do(post, "/v1/self-assessment?format=json", viewerToken, nil, &assessment)
	if len(assessment.Incidents) != 2 || assessment.ToleranceBreaches != 0 {
		t.Fatalf("assessment incidents: %d, breaches %d", len(assessment.Incidents), assessment.ToleranceBreaches)
	}
	closed := assessment.Incidents[0]
	if closed.Title != "Core ledger unavailable" || len(closed.Services) != 2 || len(closed.Actions) != 1 || closed.Lessons == "" {
		t.Errorf("closed incident section: %+v", closed)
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
		"6. Incidents and lessons learned", "Within the tolerance of 4 hours.", "Manual failover took too long",
		"Automate ledger failover", "still open at the date of this document",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("export does not mention %q", want)
		}
	}

	for action, want := range map[string]int{
		"incident.opened": 2, "incident.service_disrupted": 3, "incident.service_degraded": 1, "incident.service_restored": 2,
		"incident.resolved": 2, "incident.reopened": 1, "incident.closed": 1, "incident.notification_sent": 1,
		"incident.reportability_decided": 2,
	} {
		if n := count(t, st, tenantID, `select count(*) from audit_log where action = '`+action+`'`); n != want {
			t.Errorf("audit entries for %s = %d, want %d", action, n, want)
		}
	}
}

func TestIncidentWebhooks(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	apply(t, st, tenantID, loadBank(t))
	api := newAPI(t, st, tenantID)
	const pd, generic = "/hooks/incidents/pagerduty", "/hooks/incidents/generic"

	event := func(id, kind, incidentID, service string) map[string]any {
		return map[string]any{"event": map[string]any{
			"id": id, "event_type": kind, "resource_type": "incident", "occurred_at": time.Now().UTC().Format(time.RFC3339),
			"data": map[string]any{
				"id": incidentID, "type": "incident", "html_url": "https://halden.pagerduty.example/incidents/" + incidentID,
				"number": 42, "status": "triggered", "title": "Payments gateway 5xx rate", "urgency": "high",
				"created_at": time.Now().Add(-20 * time.Minute).UTC().Format(time.RFC3339),
				"service":    map[string]any{"id": service, "summary": "payments-gw-prod"},
				"priority":   map[string]any{"summary": "P1"},
			},
		}}
	}
	// Unsigned and wrongly signed deliveries are refused.
	if status, _ := api.hook(pd, "X-PagerDuty-Signature", "v1=", "", event("E1", "incident.triggered", "PINC1", "PGATEWAY")); status != http.StatusUnauthorized {
		t.Errorf("unsigned delivery: status %d", status)
	}
	if status, _ := api.hook(pd, "X-PagerDuty-Signature", "v1=", "the-wrong-secret", event("E1", "incident.triggered", "PINC1", "PGATEWAY")); status != http.StatusUnauthorized {
		t.Errorf("wrongly signed delivery: status %d", status)
	}
	if status, _ := api.hook(pd, "X-PagerDuty-Signature", "v1=", genericHookSecret, event("E1", "incident.triggered", "PINC1", "PGATEWAY")); status != http.StatusUnauthorized {
		t.Errorf("delivery signed with another endpoint's secret: status %d", status)
	}
	if n := count(t, st, tenantID, `select count(*) from incident`); n != 0 {
		t.Fatalf("refused deliveries created %d incidents", n)
	}

	// A resolution for an incident never seen is ignored.
	if status, result := api.hook(pd, "X-PagerDuty-Signature", "v1=", pagerDutySecret, event("E0", "incident.resolved", "PGONE", "PGATEWAY")); status != http.StatusAccepted || result.Outcome != "ignored" {
		t.Errorf("unknown resolution: status %d, %+v", status, result)
	}
	status, opened := api.hook(pd, "X-PagerDuty-Signature", "v1=", pagerDutySecret, event("E1", "incident.triggered", "PINC1", "PGATEWAY"))
	if status != http.StatusAccepted || opened.Outcome != "created" || opened.IncidentID == "" {
		t.Fatalf("triggered: status %d, %+v", status, opened)
	}
	if _, result := api.hook(pd, "X-PagerDuty-Signature", "v1=", pagerDutySecret, event("E1", "incident.triggered", "PINC1", "PGATEWAY")); result.Outcome != "duplicate" {
		t.Errorf("redelivery: %+v", result)
	}
	if _, result := api.hook(pd, "X-PagerDuty-Signature", "v1=", pagerDutySecret, event("E2", "incident.acknowledged", "PINC1", "PGATEWAY")); result.Outcome != "updated" || result.IncidentID != opened.IncidentID {
		t.Errorf("acknowledged: %+v", result)
	}
	// A note about the incident is not the incident.
	note := event("E3", "incident.annotated", "PNOTE", "PGATEWAY")
	note["event"].(map[string]any)["data"].(map[string]any)["type"] = "incident_note"
	if _, result := api.hook(pd, "X-PagerDuty-Signature", "v1=", pagerDutySecret, note); result.Outcome != "ignored" {
		t.Errorf("note: %+v", result)
	}

	// The PagerDuty service is matched to the entity that carries its id, and
	// the map says which service that puts at risk.
	var view incidentView
	api.do(http.MethodGet, "/v1/incidents/"+opened.IncidentID, viewerToken, nil, &view)
	if view.Source != "pagerduty" || view.Severity != "sev1" || view.Title != "Payments gateway 5xx rate" || view.ExternalURL == nil ||
		len(view.Entities) != 1 || view.Entities[0].Name != "Payments gateway" || len(view.Events) != 2 ||
		time.Since(view.StartedAt) < 19*time.Minute {
		t.Errorf("incident from PagerDuty: %+v, entities %+v, %d events", view.Incident, view.Entities, len(view.Events))
	}
	if c := view.clock(t, "Make a payment"); c.Confirmed || c.State != incident.StateWithin || !near(c.ElapsedSeconds, 20*60) {
		t.Errorf("predicted clock from PagerDuty: %+v", c)
	}

	// The tool resolving its incident does not stop the firm's clocks.
	payments := entityIDByKey(t, st, tenantID, "svc-outbound-payments")
	api.expect(http.StatusNoContent, http.MethodPost, "/v1/incidents/"+opened.IncidentID+"/services/"+payments+"/impact", editorToken, map[string]any{"level": "disrupted"})
	if _, result := api.hook(pd, "X-PagerDuty-Signature", "v1=", pagerDutySecret, event("E4", "incident.resolved", "PINC1", "PGATEWAY")); result.Outcome != "updated" {
		t.Errorf("resolved: %+v", result)
	}
	api.do(http.MethodGet, "/v1/incidents/"+opened.IncidentID, viewerToken, nil, &view)
	if view.Status != store.IncidentOpen || !view.clock(t, "Make a payment").Ongoing || view.Events[len(view.Events)-1].Kind != "source_resolved" {
		t.Errorf("after the tool resolved: status %s, last event %s", view.Status, view.Events[len(view.Events)-1].Kind)
	}

	// A service that matches nothing still opens an incident and says so.
	_, unknown := api.hook(pd, "X-PagerDuty-Signature", "v1=", pagerDutySecret, event("E5", "incident.triggered", "PINC2", "PUNKNOWN"))
	api.do(http.MethodGet, "/v1/incidents/"+unknown.IncidentID, viewerToken, nil, &view)
	if len(view.Entities) != 0 || !strings.Contains(string(view.Events[0].Detail), "PUNKNOWN") {
		t.Errorf("unmatched service: %d entities, event %s", len(view.Entities), view.Events[0].Detail)
	}

	// The generic webhook names entities by import key or by name.
	body := map[string]any{
		"source": "Statuspage", "external_id": "sp-77", "event_id": "d1", "title": "Card authorisation failures",
		"severity": "sev2", "url": "javascript:alert(1)", "entities": []string{"app-card-switch", "orrin card services", "nothing"},
	}
	if status, _ := api.hook(generic, "X-Battlestation-Signature", "sha256=", pagerDutySecret, body); status != http.StatusUnauthorized {
		t.Errorf("generic hook signed with the PagerDuty secret: status %d", status)
	}
	status, result := api.hook(generic, "X-Battlestation-Signature", "sha256=", genericHookSecret, body)
	if status != http.StatusAccepted || result.Outcome != "created" {
		t.Fatalf("generic hook: status %d, %+v", status, result)
	}
	view = incidentView{} // a link that is not http is dropped, so the field must not carry over
	api.do(http.MethodGet, "/v1/incidents/"+result.IncidentID, viewerToken, nil, &view)
	if view.Source != "statuspage" || len(view.Entities) != 2 || view.ExternalURL != nil || view.CreatedBy != "statuspage-webhook" {
		t.Errorf("incident from the generic hook: %+v, entities %+v", view.Incident, view.Entities)
	}
	for _, bad := range []map[string]any{
		{"source": "manual", "external_id": "x", "title": "x"},
		{"source": "tool", "title": "x"},
		{"source": "tool", "external_id": "x"},
		{"source": "tool", "external_id": "y", "title": "x", "severity": "catastrophic"},
	} {
		if status, _ := api.hook(generic, "X-Battlestation-Signature", "sha256=", genericHookSecret, bad); status != http.StatusUnprocessableEntity {
			t.Errorf("bad generic event %v: status %d", bad, status)
		}
	}
	if n := count(t, st, tenantID, `select count(*) from incident`); n != 3 {
		t.Errorf("incidents = %d, want 3", n)
	}
}
