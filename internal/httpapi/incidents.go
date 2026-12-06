package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/smerphy/resilience-battlestation/internal/auth"
	"github.com/smerphy/resilience-battlestation/internal/graph"
	"github.com/smerphy/resilience-battlestation/internal/incident"
	"github.com/smerphy/resilience-battlestation/internal/report"
	"github.com/smerphy/resilience-battlestation/internal/simulation"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

// reportingDeadlines are when the phases of a regulatory report fall due,
// for an incident the firm has decided is reportable.
type reportingDeadlines struct {
	InitialDueAt  *time.Time `json:"initial_due_at,omitempty"`
	InitialSentAt *time.Time `json:"initial_sent_at,omitempty"`
	FinalDueAt    *time.Time `json:"final_due_at,omitempty"`
	FinalSentAt   *time.Time `json:"final_sent_at,omitempty"`
}

type incidentSummary struct {
	store.Incident
	Position incident.Position `json:"position"`
}

type incidentView struct {
	store.IncidentDetail
	Position  incident.Position  `json:"position"`
	Deadlines reportingDeadlines `json:"deadlines"`
}

// incidentPosition works out the tolerance position of an incident against
// the present map, or returns the one stored when it was resolved.
func incidentPosition(pos report.Position, d store.IncidentDetail, now time.Time) incident.Position {
	if len(d.FinalPosition) > 0 {
		var stored incident.Position
		if json.Unmarshal(d.FinalPosition, &stored) == nil {
			return stored
		}
	}
	in := incident.Input{Now: now, Started: d.StartedAt, Resolved: d.ResolvedAt}
	known := map[string]bool{}
	for _, svc := range pos.Input.Services {
		known[svc.ID] = true
		in.Services = append(in.Services, incident.Service{
			ID: svc.ID, Name: svc.Name, ToleranceSeconds: svc.MaxDurationSeconds,
			CustomerSegments: customerSegments(pos.Projection, svc.ID),
		})
	}
	for _, m := range d.Impacts {
		in.Impacts = append(in.Impacts, incident.Impact{ServiceID: m.ServiceID, Level: m.Level, Start: m.StartedAt, End: m.EndedAt})
		// A service that is not designated still gets a clock, with no tolerance.
		if !known[m.ServiceID] {
			known[m.ServiceID] = true
			in.Services = append(in.Services, incident.Service{
				ID: m.ServiceID, Name: m.ServiceName, CustomerSegments: customerSegments(pos.Projection, m.ServiceID),
			})
		}
	}
	failed := make([]string, len(d.Entities))
	for i, e := range d.Entities {
		failed[i] = e.ID
	}
	sim := simulation.Run(simulation.Input{
		Projection: pos.Projection, Services: pos.Input.Services, Recovery: pos.Input.Recovery, Failed: failed,
	})
	for _, o := range sim.Outcomes {
		if o.Status == simulation.StatusUnaffected {
			continue
		}
		in.Predictions = append(in.Predictions, incident.Prediction{
			ServiceID: o.ServiceID, Down: o.Status != simulation.StatusDegraded, Path: o.Path, Notes: o.Notes,
		})
	}
	return incident.Compute(in)
}

func customerSegments(p *graph.Projection, serviceID string) []string {
	segments := []string{}
	for _, r := range p.Traverse(serviceID, graph.Dependents, 0) {
		if r.Entity.Kind == "customer_segment" {
			segments = append(segments, r.Entity.Name)
		}
	}
	sort.Strings(segments)
	return segments
}

func deadlinesFor(d store.IncidentDetail) reportingDeadlines {
	var out reportingDeadlines
	if d.Reportability != "reportable" || d.ReportabilityDecidedAt == nil {
		return out
	}
	initial := d.ReportabilityDecidedAt.Add(incident.InitialReportWindow)
	out.InitialDueAt = &initial
	if d.ResolvedAt != nil {
		final := incident.AddWorkingDays(*d.ResolvedAt, incident.FinalReportWorkingDays)
		out.FinalDueAt = &final
	}
	// Drafts are listed newest first; the earliest sending of each phase counts.
	for _, n := range d.Notifications {
		if n.SentAt == nil {
			continue
		}
		switch n.Phase {
		case incident.PhaseInitial:
			out.InitialSentAt = n.SentAt
		case incident.PhaseFinal:
			out.FinalSentAt = n.SentAt
		}
	}
	return out
}

func (a *API) loadIncidentView(ctx context.Context, id string) (incidentView, report.Position, error) {
	d, err := a.store.GetIncident(ctx, a.tenantID, id)
	if err != nil {
		return incidentView{}, report.Position{}, err
	}
	now := a.now()
	pos, err := report.LoadPosition(ctx, a.store, a.tenantID, now)
	if err != nil {
		return incidentView{}, pos, err
	}
	return incidentView{IncidentDetail: d, Position: incidentPosition(pos, d, now), Deadlines: deadlinesFor(d)}, pos, nil
}

func (a *API) handleListIncidents(w http.ResponseWriter, r *http.Request) {
	tp, err := a.parseTimePoint(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	incidents, err := a.store.ListIncidents(r.Context(), a.tenantID, r.URL.Query().Get("status"), tp.ValidAt)
	if err != nil {
		a.writeStoreError(w, r, "list incidents", err)
		return
	}
	now := a.now()
	var pos *report.Position
	out := make([]incidentSummary, 0, len(incidents))
	for _, i := range incidents {
		summary := incidentSummary{Incident: i, Position: incident.Position{At: now, Clocks: []incident.Clock{}}}
		if len(i.FinalPosition) > 0 {
			_ = json.Unmarshal(i.FinalPosition, &summary.Position)
		} else {
			// Only incidents still open need the map.
			if pos == nil {
				loaded, err := report.LoadPosition(r.Context(), a.store, a.tenantID, now)
				if err != nil {
					a.internalError(w, r, "load position", err)
					return
				}
				pos = &loaded
			}
			d, err := a.store.GetIncident(r.Context(), a.tenantID, i.ID)
			if err != nil {
				a.internalError(w, r, "get incident", err)
				return
			}
			summary.Position = incidentPosition(*pos, d, now)
		}
		out = append(out, summary)
	}
	writeJSON(w, http.StatusOK, map[string]any{"incidents": out})
}

func (a *API) handleGetIncident(w http.ResponseWriter, r *http.Request) {
	id, ok := entityID(w, r)
	if !ok {
		return
	}
	view, _, err := a.loadIncidentView(r.Context(), id)
	if err != nil {
		a.writeStoreError(w, r, "get incident", err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

type incidentBody struct {
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Severity    string     `json:"severity"`
	StartedAt   *time.Time `json:"started_at"`
	EntityIDs   []string   `json:"entity_ids"`
}

func (b incidentBody) input() store.IncidentInput {
	in := store.IncidentInput{Title: b.Title, Description: b.Description, Severity: b.Severity, EntityIDs: b.EntityIDs}
	if b.StartedAt != nil {
		in.StartedAt = *b.StartedAt
	}
	return in
}

func (a *API) handleCreateIncident(w http.ResponseWriter, r *http.Request) {
	var body incidentBody
	if !readJSON(w, r, &body) {
		return
	}
	for _, id := range body.EntityIDs {
		if _, ok := parseUUID(w, "entity_ids", id); !ok {
			return
		}
	}
	id, err := a.store.CreateIncident(r.Context(), a.tenantID, actor(r), body.input())
	if err != nil {
		a.writeStoreError(w, r, "create incident", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

// incidentAction wraps a handler that changes one incident and returns 204.
func (a *API) incidentAction(op string, fn func(r *http.Request, id string, body map[string]json.RawMessage) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := entityID(w, r)
		if !ok {
			return
		}
		body := map[string]json.RawMessage{}
		if r.ContentLength != 0 && !readJSON(w, r, &body) {
			return
		}
		if err := fn(r, id, body); err != nil {
			a.writeStoreError(w, r, op, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// field reads one optional field of a request body. A value of the wrong
// type is reported as invalid.
func field[T any](body map[string]json.RawMessage, name string) (T, error) {
	var v T
	raw, ok := body[name]
	if !ok || string(raw) == "null" {
		return v, nil
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, invalidField(name)
	}
	return v, nil
}

func invalidField(name string) error {
	return fmt.Errorf("%w: %s is not valid", store.ErrInvalid, name)
}

func isUUID(raw string) bool {
	_, err := uuid.Parse(raw)
	return err == nil
}

func (a *API) incidentRoutes(route func(pattern, role string, h http.HandlerFunc)) {
	route("GET /v1/incidents", auth.RoleViewer, a.handleListIncidents)
	route("POST /v1/incidents", auth.RoleEditor, a.handleCreateIncident)
	route("GET /v1/incidents/{id}", auth.RoleViewer, a.handleGetIncident)

	route("PATCH /v1/incidents/{id}", auth.RoleEditor, a.incidentAction("update incident", func(r *http.Request, id string, body map[string]json.RawMessage) error {
		var in incidentBody
		raw, _ := json.Marshal(body)
		if err := json.Unmarshal(raw, &in); err != nil {
			return invalidField("body")
		}
		return a.store.UpdateIncident(r.Context(), a.tenantID, actor(r), id, in.input())
	}))
	route("POST /v1/incidents/{id}/entities", auth.RoleEditor, a.incidentAction("add incident entity", func(r *http.Request, id string, body map[string]json.RawMessage) error {
		entity, err := field[string](body, "entity_id")
		if err != nil {
			return err
		}
		if !isUUID(entity) {
			return invalidField("entity_id")
		}
		return a.store.AddIncidentEntity(r.Context(), a.tenantID, actor(r), id, entity)
	}))
	route("DELETE /v1/incidents/{id}/entities/{entity}", auth.RoleEditor, a.incidentAction("remove incident entity", func(r *http.Request, id string, _ map[string]json.RawMessage) error {
		entity := r.PathValue("entity")
		if !isUUID(entity) {
			return store.ErrNotFound
		}
		return a.store.RemoveIncidentEntity(r.Context(), a.tenantID, actor(r), id, entity)
	}))
	route("POST /v1/incidents/{id}/services/{service}/impact", auth.RoleEditor, a.incidentAction("declare impact", func(r *http.Request, id string, body map[string]json.RawMessage) error {
		service := r.PathValue("service")
		if !isUUID(service) {
			return store.ErrNotFound
		}
		level, err := field[string](body, "level")
		if err != nil {
			return err
		}
		at, err := field[time.Time](body, "at")
		if err != nil {
			return err
		}
		note, err := field[string](body, "note")
		if err != nil {
			return err
		}
		return a.store.DeclareImpact(r.Context(), a.tenantID, actor(r), id, service, level, at, note)
	}))
	route("POST /v1/incidents/{id}/services/{service}/restore", auth.RoleEditor, a.incidentAction("restore service", func(r *http.Request, id string, body map[string]json.RawMessage) error {
		service := r.PathValue("service")
		if !isUUID(service) {
			return store.ErrNotFound
		}
		at, err := field[time.Time](body, "at")
		if err != nil {
			return err
		}
		note, err := field[string](body, "note")
		if err != nil {
			return err
		}
		return a.store.RestoreService(r.Context(), a.tenantID, actor(r), id, service, at, note)
	}))
	route("POST /v1/incidents/{id}/notes", auth.RoleEditor, a.incidentAction("add incident note", func(r *http.Request, id string, body map[string]json.RawMessage) error {
		text, err := field[string](body, "text")
		if err != nil {
			return err
		}
		return a.store.AddIncidentNote(r.Context(), a.tenantID, actor(r), id, text)
	}))
	route("POST /v1/incidents/{id}/reportability", auth.RoleEditor, a.incidentAction("decide reportability", func(r *http.Request, id string, body map[string]json.RawMessage) error {
		decision, err := field[string](body, "decision")
		if err != nil {
			return err
		}
		note, err := field[string](body, "note")
		if err != nil {
			return err
		}
		return a.store.DecideReportability(r.Context(), a.tenantID, actor(r), id, decision, note)
	}))
	route("POST /v1/incidents/{id}/resolve", auth.RoleEditor, a.incidentAction("resolve incident", func(r *http.Request, id string, body map[string]json.RawMessage) error {
		at, err := field[time.Time](body, "at")
		if err != nil {
			return err
		}
		d, err := a.store.GetIncident(r.Context(), a.tenantID, id)
		if err != nil {
			return err
		}
		now := a.now()
		pos, err := report.LoadPosition(r.Context(), a.store, a.tenantID, now)
		if err != nil {
			return err
		}
		// The position kept is the one at the moment of resolution.
		resolved := at
		if resolved.IsZero() {
			resolved = now
		}
		d.ResolvedAt = &resolved
		final, err := json.Marshal(incidentPosition(pos, d, resolved))
		if err != nil {
			return err
		}
		return a.store.ResolveIncident(r.Context(), a.tenantID, actor(r), id, at, final)
	}))
	route("POST /v1/incidents/{id}/reopen", auth.RoleEditor, a.incidentAction("reopen incident", func(r *http.Request, id string, body map[string]json.RawMessage) error {
		note, err := field[string](body, "note")
		if err != nil {
			return err
		}
		return a.store.ReopenIncident(r.Context(), a.tenantID, actor(r), id, note)
	}))
	route("POST /v1/incidents/{id}/close", auth.RoleEditor, a.incidentAction("close incident", func(r *http.Request, id string, body map[string]json.RawMessage) error {
		rootCause, err := field[string](body, "root_cause")
		if err != nil {
			return err
		}
		lessons, err := field[string](body, "lessons")
		if err != nil {
			return err
		}
		return a.store.CloseIncident(r.Context(), a.tenantID, actor(r), id, rootCause, lessons)
	}))
	route("POST /v1/incidents/{id}/notifications", auth.RoleEditor, a.handleDraftNotification)
	route("POST /v1/incidents/{id}/notifications/{notification}/sent", auth.RoleEditor, a.incidentAction("mark notification sent", func(r *http.Request, id string, body map[string]json.RawMessage) error {
		notification := r.PathValue("notification")
		if !isUUID(notification) {
			return store.ErrNotFound
		}
		sentTo, err := field[string](body, "sent_to")
		if err != nil {
			return err
		}
		at, err := field[time.Time](body, "at")
		if err != nil {
			return err
		}
		return a.store.MarkNotificationSent(r.Context(), a.tenantID, actor(r), id, notification, sentTo, at)
	}))
}

// handleDraftNotification writes a notification draft from the incident as it
// stands and stores it.
func (a *API) handleDraftNotification(w http.ResponseWriter, r *http.Request) {
	id, ok := entityID(w, r)
	if !ok {
		return
	}
	var body struct {
		Phase string `json:"phase"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if !incident.ValidPhase(body.Phase) {
		writeError(w, http.StatusUnprocessableEntity, "the phase is initial, intermediate or final")
		return
	}
	view, _, err := a.loadIncidentView(r.Context(), id)
	if err != nil {
		a.writeStoreError(w, r, "get incident", err)
		return
	}
	tenant, err := a.store.GetTenant(r.Context(), a.tenantID)
	if err != nil {
		a.internalError(w, r, "get tenant", err)
		return
	}
	actions, err := a.store.ListRemediations(r.Context(), a.tenantID, a.now())
	if err != nil {
		a.internalError(w, r, "list remediations", err)
		return
	}
	content, err := a.notificationDraft(view, actions, body.Phase, tenant.Name, actor(r)).Render()
	if err != nil {
		a.internalError(w, r, "render notification", err)
		return
	}
	notificationID, err := a.store.SaveNotification(r.Context(), a.tenantID, actor(r), id, body.Phase, content)
	if err != nil {
		a.writeStoreError(w, r, "save notification", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": notificationID, "content": content})
}

func (a *API) notificationDraft(view incidentView, actions []store.Remediation, phase, firm, by string) incident.Draft {
	d := incident.Draft{
		Phase: phase, Firm: firm, GeneratedAt: a.now(), GeneratedBy: by,
		Reference: view.ID, Title: view.Title, Description: view.Description, Severity: view.Severity, Status: view.Status,
		StartedAt: view.StartedAt, DetectedAt: view.DetectedAt, ResolvedAt: view.ResolvedAt,
		Reportability: view.Reportability, ReportabilityAt: view.ReportabilityDecidedAt, ReportabilityNote: view.ReportabilityNote,
		InitialDueAt: view.Deadlines.InitialDueAt, FinalDueAt: view.Deadlines.FinalDueAt,
		Position: view.Position, RootCause: view.RootCause, Lessons: view.Lessons,
	}
	if view.ExternalID != nil {
		d.Reference = view.Source + " " + *view.ExternalID
	}
	if view.ReportabilityDecidedBy != nil {
		d.ReportabilityBy = *view.ReportabilityDecidedBy
	}
	// Third parties are those failing, and those on the way from an affected
	// service to what is failing.
	thirdParties := map[string]bool{}
	for _, e := range view.Entities {
		d.Failing = append(d.Failing, incident.Named{Name: e.Name, Kind: kindLabel(e.Kind)})
		if e.Kind == "third_party" {
			thirdParties[e.Name] = true
		}
	}
	for _, c := range view.Position.Clocks {
		for _, step := range c.Path {
			if step.Kind == "third_party" {
				thirdParties[step.Name] = true
			}
		}
	}
	for name := range thirdParties {
		d.ThirdParties = append(d.ThirdParties, name)
	}
	sort.Strings(d.ThirdParties)
	for _, e := range view.Events {
		if e.Kind != "note" {
			continue
		}
		var detail struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(e.Detail, &detail) == nil && detail.Text != "" {
			d.Notes = append(d.Notes, incident.TimelineNote{At: e.At, By: e.Actor, Text: detail.Text})
		}
	}
	for _, act := range actions {
		if act.SubjectType == store.SubjectIncident && act.SubjectRef == view.ID {
			d.Actions = append(d.Actions, incident.Action{Title: act.Title, Owner: act.Owner, Due: act.DueDate, Status: act.Status})
		}
	}
	return d
}

func kindLabel(kind string) string {
	out := []rune(kind)
	for i, r := range out {
		if r == '_' {
			out[i] = ' '
		}
	}
	return string(out)
}
