package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/analysis"
	"github.com/smerphy/resilience-battlestation/internal/auth"
	"github.com/smerphy/resilience-battlestation/internal/graph"
	"github.com/smerphy/resilience-battlestation/internal/report"
	"github.com/smerphy/resilience-battlestation/internal/simulation"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

// scenarioView is a scenario with the entities it fails named.
type scenarioView struct {
	store.Scenario
	Entities []analysis.PathStep `json:"entities"`
	// MissingEntities counts chosen entities that are no longer in the map.
	MissingEntities int `json:"missing_entities"`
}

func viewScenario(p *graph.Projection, sc store.Scenario) scenarioView {
	view := scenarioView{Scenario: sc, Entities: []analysis.PathStep{}}
	for _, id := range sc.EntityIDs {
		if e, ok := p.Entity(id); ok {
			view.Entities = append(view.Entities, analysis.PathStep{ID: e.ID, Name: e.Name, Kind: e.Kind})
		} else {
			view.MissingEntities++
		}
	}
	return view
}

func (a *API) handleListScenarios(w http.ResponseWriter, r *http.Request) {
	scenarios, err := a.store.ListScenarios(r.Context(), a.tenantID, r.URL.Query().Get("include_archived") == "true")
	if err != nil {
		a.internalError(w, r, "list scenarios", err)
		return
	}
	now := a.now().UTC()
	projection, err := a.store.LoadProjection(r.Context(), a.tenantID, now, now)
	if err != nil {
		a.internalError(w, r, "load projection", err)
		return
	}
	views := make([]scenarioView, len(scenarios))
	for i, sc := range scenarios {
		views[i] = viewScenario(projection, sc)
	}
	writeJSON(w, http.StatusOK, map[string]any{"scenarios": views, "categories": store.ScenarioCategories})
}

// handleSaveScenario creates a scenario, or replaces one when the path has an id.
func (a *API) handleSaveScenario(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name                 string   `json:"name"`
		Category             string   `json:"category"`
		Description          string   `json:"description"`
		EntityIDs            []string `json:"entity_ids"`
		AssumedOutageSeconds *float64 `json:"assumed_outage_seconds"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	in := store.ScenarioInput{
		Name: body.Name, Category: body.Category, Description: body.Description,
		EntityIDs: body.EntityIDs, AssumedOutageSeconds: body.AssumedOutageSeconds,
	}
	if r.PathValue("id") == "" {
		id, err := a.store.CreateScenario(r.Context(), a.tenantID, actor(r), in)
		if err != nil {
			a.writeStoreError(w, r, "create scenario", err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"id": id})
		return
	}
	id, ok := entityID(w, r)
	if !ok {
		return
	}
	if err := a.store.UpdateScenario(r.Context(), a.tenantID, actor(r), id, in); err != nil {
		a.writeStoreError(w, r, "update scenario", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) handleArchiveScenario(w http.ResponseWriter, r *http.Request) {
	id, ok := entityID(w, r)
	if !ok {
		return
	}
	if err := a.store.ArchiveScenario(r.Context(), a.tenantID, actor(r), id); err != nil {
		a.writeStoreError(w, r, "archive scenario", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// scenarioSnapshot is the definition a simulation ran, kept with a test.
type scenarioSnapshot struct {
	Name                 string              `json:"name"`
	Category             string              `json:"category"`
	Description          string              `json:"description"`
	Revision             int                 `json:"revision"`
	AssumedOutageSeconds *float64            `json:"assumed_outage_seconds,omitempty"`
	Entities             []analysis.PathStep `json:"entities"`
	// MissingEntityIDs were part of the scenario but not in the map tested.
	MissingEntityIDs []string `json:"missing_entity_ids"`
}

type simulationView struct {
	ValidAt  time.Time         `json:"valid_at"`
	Scenario scenarioSnapshot  `json:"scenario"`
	Result   simulation.Result `json:"result"`
}

// simulate runs a scenario against the map at validAt.
func (a *API) simulate(ctx context.Context, sc store.Scenario, validAt time.Time) (simulationView, error) {
	pos, err := report.LoadPosition(ctx, a.store, a.tenantID, validAt)
	if err != nil {
		return simulationView{}, err
	}
	snapshot := scenarioSnapshot{
		Name: sc.Name, Category: sc.Category, Description: sc.Description, Revision: sc.Revision,
		AssumedOutageSeconds: sc.AssumedOutageSeconds, MissingEntityIDs: []string{},
	}
	for _, id := range sc.EntityIDs {
		if _, ok := pos.Projection.Entity(id); !ok {
			snapshot.MissingEntityIDs = append(snapshot.MissingEntityIDs, id)
		}
	}
	result := simulation.Run(simulation.Input{
		Projection: pos.Projection, Services: pos.Input.Services, Recovery: pos.Input.Recovery,
		Failed: sc.EntityIDs, AssumedOutageSeconds: sc.AssumedOutageSeconds,
	})
	snapshot.Entities = result.Failed
	return simulationView{ValidAt: validAt, Scenario: snapshot, Result: result}, nil
}

// loadAndSimulate handles the parts shared by a dry run and a recorded test.
func (a *API) loadAndSimulate(w http.ResponseWriter, r *http.Request, validAt time.Time) (store.Scenario, simulationView, bool) {
	id, ok := entityID(w, r)
	if !ok {
		return store.Scenario{}, simulationView{}, false
	}
	sc, err := a.store.GetScenario(r.Context(), a.tenantID, id)
	if err != nil {
		a.writeStoreError(w, r, "get scenario", err)
		return sc, simulationView{}, false
	}
	view, err := a.simulate(r.Context(), sc, validAt)
	if err != nil {
		a.internalError(w, r, "simulate scenario", err)
		return sc, view, false
	}
	return sc, view, true
}

// handleSimulateScenario runs a scenario without recording anything.
func (a *API) handleSimulateScenario(w http.ResponseWriter, r *http.Request) {
	tp, err := a.parseTimePoint(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, view, ok := a.loadAndSimulate(w, r, tp.ValidAt); ok {
		writeJSON(w, http.StatusOK, view)
	}
}

// handleRecordScenarioTest runs a scenario against the present map and keeps
// the result as a test record.
func (a *API) handleRecordScenarioTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TestType    string `json:"test_type"`
		Notes       string `json:"notes"`
		EvidenceURI string `json:"evidence_uri"`
	}
	if r.ContentLength != 0 && !readJSON(w, r, &body) {
		return
	}
	if body.TestType == "" {
		body.TestType = "simulation"
	}
	sc, view, ok := a.loadAndSimulate(w, r, a.now().UTC())
	if !ok {
		return
	}
	if sc.ArchivedAt != nil {
		writeError(w, http.StatusConflict, "This scenario is archived.")
		return
	}
	if len(view.Result.Failed) == 0 {
		writeError(w, http.StatusConflict, "Nothing this scenario fails is in the map any more. Edit the scenario first.")
		return
	}
	id, err := a.store.RecordScenarioTest(r.Context(), a.tenantID, actor(r), store.NewScenarioTest{
		ScenarioID: sc.ID, ScenarioRevision: sc.Revision, Scenario: view.Scenario, TestType: body.TestType,
		ValidAt: view.ValidAt, Notes: body.Notes, EvidenceURI: body.EvidenceURI,
		Result: view.Result, WorstStatus: view.Result.Worst(),
	})
	if err != nil {
		a.writeStoreError(w, r, "record scenario test", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "worst_status": view.Result.Worst()})
}

func (a *API) handleListScenarioTests(w http.ResponseWriter, r *http.Request) {
	scenarioID := r.URL.Query().Get("scenario_id")
	if scenarioID != "" {
		if _, ok := parseUUID(w, "scenario_id", scenarioID); !ok {
			return
		}
	}
	tp, err := a.parseTimePoint(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	tests, err := a.store.ListScenarioTests(r.Context(), a.tenantID, scenarioID, tp.ValidAt)
	if err != nil {
		a.internalError(w, r, "list scenario tests", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tests": tests})
}

func (a *API) handleGetScenarioTest(w http.ResponseWriter, r *http.Request) {
	id, ok := entityID(w, r)
	if !ok {
		return
	}
	test, err := a.store.GetScenarioTest(r.Context(), a.tenantID, id)
	if err != nil {
		a.writeStoreError(w, r, "get scenario test", err)
		return
	}
	writeJSON(w, http.StatusOK, test)
}

func (a *API) handleListRemediations(w http.ResponseWriter, r *http.Request) {
	tp, err := a.parseTimePoint(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	actions, err := a.store.ListRemediations(r.Context(), a.tenantID, tp.ValidAt)
	if err != nil {
		a.internalError(w, r, "list remediations", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"remediations": actions})
}

func (a *API) handleCreateRemediation(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SubjectType  string `json:"subject_type"`
		SubjectRef   string `json:"subject_ref"`
		SubjectTitle string `json:"subject_title"`
		ServiceID    string `json:"service_id"`
		Title        string `json:"title"`
		Description  string `json:"description"`
		Owner        string `json:"owner"`
		DueDate      string `json:"due_date"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if body.ServiceID != "" {
		if _, ok := parseUUID(w, "service_id", body.ServiceID); !ok {
			return
		}
	}
	id, err := a.store.CreateRemediation(r.Context(), a.tenantID, actor(r), store.RemediationInput{
		SubjectType: body.SubjectType, SubjectRef: body.SubjectRef, SubjectTitle: body.SubjectTitle, ServiceID: body.ServiceID,
		Title: body.Title, Description: body.Description, Owner: body.Owner, DueDate: body.DueDate,
	})
	if err != nil {
		a.writeStoreError(w, r, "create remediation", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (a *API) handleUpdateRemediation(w http.ResponseWriter, r *http.Request) {
	id, ok := entityID(w, r)
	if !ok {
		return
	}
	var body struct {
		Status     string `json:"status"`
		StatusNote string `json:"status_note"`
		Owner      string `json:"owner"`
		DueDate    string `json:"due_date"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	principal, _ := auth.PrincipalFrom(r.Context())
	err := a.store.UpdateRemediation(r.Context(), a.tenantID, actor(r), id, store.RemediationUpdate{
		Status: body.Status, StatusNote: body.StatusNote, Owner: body.Owner, DueDate: body.DueDate,
	}, principal.Can(auth.RoleEditor), principal.Can(auth.RoleApprover))
	if err != nil {
		a.writeStoreError(w, r, "update remediation", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
