package httpapi

import (
	"context"
	"net/http"
	"sort"

	"github.com/smerphy/resilience-battlestation/internal/discovery"
	"github.com/smerphy/resilience-battlestation/internal/graph"
)

// connectorView is a connector as the API shows it. Settings and the secret
// reference stay with whoever operates the server.
type connectorView struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Kind            string         `json:"kind"`
	Mode            string         `json:"mode"`
	Enabled         bool           `json:"enabled"`
	IntervalSeconds *float64       `json:"interval_seconds,omitempty"`
	LastRun         *discovery.Run `json:"last_run"`
	OpenDrift       int            `json:"open_drift"`
}

func (a *API) handleListConnectors(w http.ResponseWriter, r *http.Request) {
	statuses, err := a.discovery.List(r.Context())
	if err != nil {
		a.internalError(w, r, "list connectors", err)
		return
	}
	views := make([]connectorView, len(statuses))
	for i, s := range statuses {
		views[i] = connectorView{
			ID: s.ID, Name: s.Name, Kind: s.Kind, Mode: s.Mode, Enabled: s.Enabled,
			IntervalSeconds: s.IntervalSeconds, LastRun: s.LastRun, OpenDrift: s.OpenDrift,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"connectors": views})
}

// handleRunConnector starts a run and returns at once: a run can take longer
// than a request may. The caller follows it through the connector list.
func (a *API) handleRunConnector(w http.ResponseWriter, r *http.Request) {
	id, ok := entityID(w, r)
	if !ok {
		return
	}
	run, finish, err := a.discovery.Start(r.Context(), id, actor(r))
	if err != nil {
		a.writeStoreError(w, r, "start connector run", err)
		return
	}
	go func() {
		if _, err := finish(context.WithoutCancel(r.Context())); err != nil {
			a.log.Error("connector run", "connector_id", id, "error", err)
		}
	}()
	writeJSON(w, http.StatusAccepted, run)
}

// driftView is a drift item with the business services that rely on what it
// concerns, so that reviewers can see what is at stake.
type driftView struct {
	discovery.Item
	AffectedServices []string `json:"affected_services"`
}

func (a *API) handleListDrift(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	if status == "" {
		status = discovery.StatusOpen
	}
	items, err := a.discovery.ListDrift(r.Context(), status)
	if err != nil {
		a.writeStoreError(w, r, "list drift", err)
		return
	}
	now := a.now().UTC()
	projection, err := a.store.LoadProjection(r.Context(), a.tenantID, now, now)
	if err != nil {
		a.internalError(w, r, "load projection", err)
		return
	}
	views := make([]driftView, len(items))
	for i, item := range items {
		views[i] = driftView{Item: item, AffectedServices: affectedServices(projection, item)}
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": status, "items": views})
}

// affectedServices names the business services that depend on the entities a
// drift item concerns.
func affectedServices(p *graph.Projection, item discovery.Item) []string {
	var ids []string
	if item.EntityID != nil {
		ids = append(ids, *item.EntityID)
	}
	if rel := item.Detail.Relationship; rel != nil {
		ids = append(ids, rel.Source.ID)
	}
	for _, candidate := range item.Detail.Candidates {
		ids = append(ids, candidate.ID)
	}
	names := map[string]bool{}
	for _, id := range ids {
		if e, ok := p.Entity(id); ok && e.Kind == "business_service" {
			names[e.Name] = true
		}
		for _, reached := range p.Traverse(id, graph.Dependents, 0) {
			if reached.Entity.Kind == "business_service" {
				names[reached.Entity.Name] = true
			}
		}
	}
	out := make([]string, 0, len(names))
	for name := range names {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (a *API) handleAcceptDrift(w http.ResponseWriter, r *http.Request) {
	id, ok := entityID(w, r)
	if !ok {
		return
	}
	var body struct {
		EntityID  string `json:"entity_id"`
		CreateNew bool   `json:"create_new"`
		Note      string `json:"note"`
	}
	if r.ContentLength != 0 && !readJSON(w, r, &body) {
		return
	}
	if body.EntityID != "" {
		if _, ok := parseUUID(w, "entity_id", body.EntityID); !ok {
			return
		}
	}
	opts := discovery.AcceptOptions{EntityID: body.EntityID, CreateNew: body.CreateNew, Note: body.Note}
	if err := a.discovery.Accept(r.Context(), id, actor(r), opts); err != nil {
		a.writeStoreError(w, r, "accept drift", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) handleDismissDrift(w http.ResponseWriter, r *http.Request) {
	id, ok := entityID(w, r)
	if !ok {
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if err := a.discovery.Dismiss(r.Context(), id, actor(r), body.Note); err != nil {
		a.writeStoreError(w, r, "dismiss drift", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
