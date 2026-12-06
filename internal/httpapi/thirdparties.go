package httpapi

import (
	"bytes"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/auth"
	"github.com/smerphy/resilience-battlestation/internal/incident"
	"github.com/smerphy/resilience-battlestation/internal/regdata"
	"github.com/smerphy/resilience-battlestation/internal/report"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

func (a *API) thirdPartyRoutes(route func(pattern, role string, h http.HandlerFunc)) {
	route("GET /v1/third-parties", auth.RoleViewer, a.handleThirdParties)
	route("GET /v1/third-parties/reference", auth.RoleViewer, a.handleThirdPartyReference)
	route("POST /v1/third-parties/uk-register", auth.RoleViewer, a.handleUKRegister)
	route("POST /v1/third-parties/dora-register", auth.RoleViewer, a.handleDORARegister)
	route("POST /v1/arrangements", auth.RoleEditor, a.handleCreateArrangement)
	route("PUT /v1/arrangements/{id}", auth.RoleEditor, a.handleUpdateArrangement)
	route("GET /v1/firm-profile", auth.RoleViewer, a.handleGetFirmProfile)
	route("PUT /v1/firm-profile", auth.RoleEditor, a.handleSaveFirmProfile)
	route("POST /v1/incidents/{id}/report-form", auth.RoleViewer, a.handleIncidentReportForm)
}

// loadThirdParties reads the register against the map at valid_at. The
// register is not kept in time: arrangements added after valid_at are left
// out, and the rest are shown as they stand now.
func (a *API) loadThirdParties(w http.ResponseWriter, r *http.Request) (report.Position, report.ThirdParties, bool) {
	pos, ok := a.loadPosition(w, r)
	if !ok {
		return pos, report.ThirdParties{}, false
	}
	all, err := a.store.ListArrangements(r.Context(), a.tenantID)
	if err != nil {
		a.internalError(w, r, "list arrangements", err)
		return pos, report.ThirdParties{}, false
	}
	arrangements := make([]store.Arrangement, 0, len(all))
	for _, arrangement := range all {
		if !arrangement.CreatedAt.After(pos.ValidAt) {
			arrangements = append(arrangements, arrangement)
		}
	}
	return pos, report.BuildThirdParties(pos, arrangements), true
}

func (a *API) handleThirdParties(w http.ResponseWriter, r *http.Request) {
	if _, tp, ok := a.loadThirdParties(w, r); ok {
		writeJSON(w, http.StatusOK, tp)
	}
}

// handleThirdPartyReference returns the regulators' lists an arrangement is
// recorded against.
func (a *API) handleThirdPartyReference(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"service_types":          regdata.ServiceTypes,
		"materiality_reasons":    regdata.MaterialityReasons,
		"function_categories":    regdata.FunctionCategories,
		"ict_service_types":      regdata.ICTServiceTypes,
		"financial_entity_types": regdata.FinancialEntityTypes,
		"countries":              regdata.Countries(),
	})
}

type arrangementBody struct {
	Reference        string `json:"reference"`
	ProviderEntityID string `json:"provider_entity_id"`
	store.ArrangementDetail
}

func (a *API) handleCreateArrangement(w http.ResponseWriter, r *http.Request) {
	var body arrangementBody
	if !readJSON(w, r, &body) {
		return
	}
	providerID, ok := parseUUID(w, "provider_entity_id", body.ProviderEntityID)
	if !ok {
		return
	}
	id, err := a.store.CreateArrangement(r.Context(), a.tenantID, actor(r), body.Reference, providerID, body.ArrangementDetail)
	if err != nil {
		a.writeStoreError(w, r, "create arrangement", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (a *API) handleUpdateArrangement(w http.ResponseWriter, r *http.Request) {
	id, ok := entityID(w, r)
	if !ok {
		return
	}
	var body arrangementBody
	if !readJSON(w, r, &body) {
		return
	}
	if err := a.store.UpdateArrangement(r.Context(), a.tenantID, actor(r), id, body.ArrangementDetail); err != nil {
		a.writeStoreError(w, r, "update arrangement", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

func (a *API) handleGetFirmProfile(w http.ResponseWriter, r *http.Request) {
	profile, err := a.store.GetFirmProfile(r.Context(), a.tenantID)
	if err != nil {
		a.writeStoreError(w, r, "get firm profile", err)
		return
	}
	writeJSON(w, http.StatusOK, profile)
}

func (a *API) handleSaveFirmProfile(w http.ResponseWriter, r *http.Request) {
	var body store.FirmProfile
	if !readJSON(w, r, &body) {
		return
	}
	if err := a.store.SaveFirmProfile(r.Context(), a.tenantID, actor(r), body); err != nil {
		a.writeStoreError(w, r, "save firm profile", err)
		return
	}
	a.handleGetFirmProfile(w, r)
}

// sendFile writes an export as a download that is never cached.
func sendFile(w http.ResponseWriter, contentType, name string, content []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}

// handleUKRegister exports the register of material third-party
// arrangements, laid out as the UK regulators' template. It is a POST
// because every export is recorded in the audit log.
func (a *API) handleUKRegister(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	if format != "csv" && format != "json" {
		writeError(w, http.StatusBadRequest, "format must be csv or json")
		return
	}
	submission := 1
	if raw := r.URL.Query().Get("submission"); raw != "" {
		var err error
		if submission, err = strconv.Atoi(raw); err != nil || submission < 1 {
			writeError(w, http.StatusBadRequest, "submission must be a whole number from 1")
			return
		}
	}
	_, tp, ok := a.loadThirdParties(w, r)
	if !ok {
		return
	}
	firm, err := a.store.GetFirmProfile(r.Context(), a.tenantID)
	if err != nil {
		a.internalError(w, r, "get firm profile", err)
		return
	}
	register := report.BuildUKRegister(tp, firm, submission)
	var file bytes.Buffer
	if format == "csv" {
		if err := register.WriteCSV(&file); err != nil {
			a.internalError(w, r, "write register", err)
			return
		}
	}
	if !a.recordExport(w, r, "third_party_register.export", map[string]any{
		"valid_at": tp.ValidAt.Format(time.RFC3339), "format": format, "rows": len(register.Rows), "issues": len(register.Issues),
	}) {
		return
	}
	if format == "json" {
		writeJSON(w, http.StatusOK, register)
		return
	}
	sendFile(w, "text/csv; charset=utf-8", fmt.Sprintf("material-third-party-register-%s.csv", tp.ValidAt.Format("2006-01-02")), file.Bytes())
}

// handleDORARegister exports the DORA register of information as the EBA's
// plain-csv reporting package, or as JSON with what is left to complete.
func (a *API) handleDORARegister(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	if format != "zip" && format != "json" {
		writeError(w, http.StatusBadRequest, "format must be zip or json")
		return
	}
	pos, tp, ok := a.loadThirdParties(w, r)
	if !ok {
		return
	}
	firm, err := a.store.GetFirmProfile(r.Context(), a.tenantID)
	if err != nil {
		a.internalError(w, r, "get firm profile", err)
		return
	}
	objectives, err := a.store.LoadRecoveryObjectives(r.Context(), a.tenantID, pos.ValidAt)
	if err != nil {
		a.internalError(w, r, "load recovery objectives", err)
		return
	}
	register := report.BuildDORARegister(pos, tp, firm, objectives)
	name := register.PackageName(firm.Country, a.now())
	var file bytes.Buffer
	if format == "zip" {
		if err := register.WritePackage(&file, name); err != nil {
			a.internalError(w, r, "write register of information", err)
			return
		}
	}
	contracts := 0
	for _, t := range register.Tables {
		if t.Code == "B_02.01" {
			contracts = len(t.Rows)
		}
	}
	if !a.recordExport(w, r, "dora_register.export", map[string]any{
		"valid_at": pos.ValidAt.Format(time.RFC3339), "format": format, "contracts": contracts,
		"issues": len(register.Issues), "blocking": register.Blocking,
	}) {
		return
	}
	if format == "json" {
		writeJSON(w, http.StatusOK, register)
		return
	}
	sendFile(w, "application/zip", name+".zip", file.Bytes())
}

// recordExport writes the audit entry for an export. Nothing is sent unless
// it is recorded.
func (a *API) recordExport(w http.ResponseWriter, r *http.Request, action string, detail map[string]any) bool {
	if err := a.store.RecordAudit(r.Context(), a.tenantID, actor(r), action, "tenant", a.tenantID.String(), detail); err != nil {
		a.internalError(w, r, "record export", err)
		return false
	}
	return true
}

// handleIncidentReportForm completes the regulators' operational incident
// report form from the incident as it stands, for one phase.
func (a *API) handleIncidentReportForm(w http.ResponseWriter, r *http.Request) {
	id, ok := entityID(w, r)
	if !ok {
		return
	}
	phase, format := r.URL.Query().Get("phase"), r.URL.Query().Get("format")
	if !incident.ValidPhase(phase) {
		writeError(w, http.StatusBadRequest, "phase must be initial, intermediate or final")
		return
	}
	if format != "csv" && format != "json" {
		writeError(w, http.StatusBadRequest, "format must be csv or json")
		return
	}
	view, pos, err := a.loadIncidentView(r.Context(), id)
	if err != nil {
		a.writeStoreError(w, r, "get incident", err)
		return
	}
	actions, err := a.store.ListRemediations(r.Context(), a.tenantID, a.now())
	if err != nil {
		a.internalError(w, r, "list remediations", err)
		return
	}
	in := incident.FormInput{
		Phase: phase, Now: a.now().UTC(), Status: view.Status, Title: view.Title, Description: view.Description,
		Severity: view.Severity, Source: view.Source, StartedAt: view.StartedAt, DetectedAt: view.DetectedAt,
		ResolvedAt: view.ResolvedAt, ClosedAt: view.ClosedAt, RootCause: view.RootCause, Lessons: view.Lessons,
		ReportabilityNote: view.ReportabilityNote, Position: view.Position, Designated: map[string]bool{},
	}
	for _, svc := range pos.Input.Services {
		in.Designated[svc.ID] = true
	}
	for _, e := range view.Entities {
		resource := incident.FailingResource{Name: e.Name, Kind: e.Kind}
		if entity, found := pos.Projection.Entity(e.ID); found {
			resource.Pillar = entity.Pillar
			if lei, isText := entity.Attributes["lei"].(string); isText {
				resource.LEI = lei
			}
		}
		in.Failing = append(in.Failing, resource)
	}
	for _, act := range actions {
		if act.SubjectType == store.SubjectIncident && act.SubjectRef == view.ID {
			in.Actions = append(in.Actions, incident.Action{Title: act.Title, Owner: act.Owner, Due: act.DueDate, Status: act.Status})
		}
	}
	form := incident.BuildForm(in)
	var file bytes.Buffer
	if format == "csv" {
		if err := form.WriteCSV(&file); err != nil {
			a.internalError(w, r, "write report form", err)
			return
		}
	}
	if err := a.store.RecordAudit(r.Context(), a.tenantID, actor(r), "incident.report_form", "incident", id, map[string]any{
		"phase": phase, "format": format, "outstanding": form.Outstanding,
	}); err != nil {
		a.internalError(w, r, "record export", err)
		return
	}
	if format == "json" {
		writeJSON(w, http.StatusOK, form)
		return
	}
	sendFile(w, "text/csv; charset=utf-8", fmt.Sprintf("incident-report-%s-%s.csv", phase, id[:8]), file.Bytes())
}
