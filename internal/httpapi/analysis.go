package httpapi

import (
	"bytes"
	"fmt"
	"net/http"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/analysis"
	"github.com/smerphy/resilience-battlestation/internal/report"
)

// loadPosition reads the firm's position at valid_at. Analysis always uses
// what was known at that same moment, so known_at is refused.
func (a *API) loadPosition(w http.ResponseWriter, r *http.Request) (report.Position, bool) {
	tp, err := a.parseTimePoint(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return report.Position{}, false
	}
	if r.URL.Query().Has("known_at") {
		writeError(w, http.StatusBadRequest, "known_at is not supported here: analysis uses what was known at valid_at")
		return report.Position{}, false
	}
	pos, err := report.LoadPosition(r.Context(), a.store, a.tenantID, tp.ValidAt)
	if err != nil {
		a.internalError(w, r, "load position", err)
		return report.Position{}, false
	}
	return pos, true
}

func (a *API) handleAnalysis(w http.ResponseWriter, r *http.Request) {
	pos, ok := a.loadPosition(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ValidAt time.Time `json:"valid_at"`
		analysis.Result
	}{pos.ValidAt, pos.Analysis})
}

// handleSelfAssessment generates the self-assessment draft. It is a POST
// because every export is recorded in the audit log.
func (a *API) handleSelfAssessment(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	if format == "" {
		format = "html"
	}
	if format != "html" && format != "json" {
		writeError(w, http.StatusBadRequest, "format must be html or json")
		return
	}
	pos, ok := a.loadPosition(w, r)
	if !ok {
		return
	}
	tenant, err := a.store.GetTenant(r.Context(), a.tenantID)
	if err != nil {
		a.internalError(w, r, "get tenant", err)
		return
	}
	evidence, err := report.LoadEvidence(r.Context(), a.store, a.tenantID, pos.ValidAt)
	if err != nil {
		a.internalError(w, r, "load evidence", err)
		return
	}
	doc := report.BuildAssessment(pos, evidence, tenant.Name, actor(r), a.now().UTC())

	var page bytes.Buffer
	if format == "html" {
		if err := report.RenderHTML(&page, doc); err != nil {
			a.internalError(w, r, "render self-assessment", err)
			return
		}
	}

	// The export is recorded before anything is sent: no record, no document.
	err = a.store.RecordAudit(r.Context(), a.tenantID, actor(r), "self_assessment.export", "tenant", a.tenantID.String(), map[string]any{
		"valid_at": pos.ValidAt.Format(time.RFC3339),
		"format":   format,
		"services": len(doc.Services),
		"findings": len(doc.Findings),
	})
	if err != nil {
		a.internalError(w, r, "record export", err)
		return
	}

	if format == "json" {
		writeJSON(w, http.StatusOK, doc)
		return
	}
	name := fmt.Sprintf("self-assessment-%s-%s.html", tenant.Slug, pos.ValidAt.Format("2006-01-02"))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(page.Bytes())
}

// handlePosture returns the posture board: every important business service
// with its tolerance, testing, mapping, vulnerabilities, remediation and
// open incidents.
func (a *API) handlePosture(w http.ResponseWriter, r *http.Request) {
	pos, ok := a.loadPosition(w, r)
	if !ok {
		return
	}
	evidence, err := report.LoadEvidence(r.Context(), a.store, a.tenantID, pos.ValidAt)
	if err != nil {
		a.internalError(w, r, "load evidence", err)
		return
	}
	now := a.now()
	open := []report.OpenIncident{}
	for _, i := range evidence.Incidents {
		if i.ResolvedAt != nil && !i.ResolvedAt.After(pos.ValidAt) {
			continue
		}
		entry := report.OpenIncident{Incident: i}
		// A live incident gets its running clocks. One that has since been
		// resolved was open at the moment viewed, but its position then is
		// not stored, so it is listed without clocks.
		if i.ResolvedAt == nil {
			d, err := a.store.GetIncident(r.Context(), a.tenantID, i.ID)
			if err != nil {
				a.internalError(w, r, "get incident", err)
				return
			}
			position := incidentPosition(pos, d, now)
			entry.Position = &position
			for _, e := range d.Entities {
				entry.FailingIDs = append(entry.FailingIDs, e.ID)
			}
		}
		open = append(open, entry)
	}
	writeJSON(w, http.StatusOK, report.BuildPosture(pos, evidence, open))
}
