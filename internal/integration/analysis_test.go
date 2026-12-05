package integration

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/analysis"
	"github.com/smerphy/resilience-battlestation/internal/report"
)

type analysisResponse struct {
	ValidAt time.Time `json:"valid_at"`
	analysis.Result
}

func find(result analysis.Result, findingType, entityName string) *analysis.Finding {
	for i, f := range result.Findings {
		if f.Type == findingType && f.EntityName == entityName {
			return &result.Findings[i]
		}
	}
	return nil
}

func TestAnalysisFindsPlantedVulnerabilities(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	apply(t, st, tenantID, loadBank(t))
	api := newAPI(t, st, tenantID)

	api.expect(http.StatusUnauthorized, http.MethodGet, "/v1/analysis", "", nil)
	api.expect(http.StatusForbidden, http.MethodGet, "/v1/analysis", noRoleToken, nil)
	api.expect(http.StatusBadRequest, http.MethodGet, "/v1/analysis?known_at=2026-01-01T00:00:00Z", viewerToken, nil)

	var got analysisResponse
	if status := api.do(http.MethodGet, "/v1/analysis", viewerToken, nil, &got); status != http.StatusOK {
		t.Fatalf("analysis: status %d", status)
	}
	// Three services are approved; the fourth is only proposed.
	if got.ServicesAnalysed != 3 {
		t.Errorf("services analysed = %d, want 3", got.ServicesAnalysed)
	}

	planted := []struct {
		findingType, entity, severity, service string
	}{
		{analysis.TypeSinglePointOfFailure, "Payments HSM", analysis.SeverityMedium, "Make a payment"},
		{analysis.TypeRecoveryExceeds, "Core banking ledger", analysis.SeverityCritical, "Make a payment"},
		{analysis.TypeRecoveryExceeds, "Payments HSM", analysis.SeverityHigh, "Make a payment"},
		{analysis.TypeFailoverExceeds, "Mainframe LPAR primary", analysis.SeverityHigh, "Make a payment"},
		{analysis.TypeKeyPerson, "Mainframe batch specialist", analysis.SeverityHigh, "Make a payment"},
		{analysis.TypeConcentration, "Stratus Cloud", analysis.SeverityHigh, "Pay by debit card"},
		{analysis.TypeNoRecoveryObjective, "Orrin Card Services", analysis.SeverityLow, "Pay by debit card"},
	}
	for _, want := range planted {
		f := find(got.Result, want.findingType, want.entity)
		if f == nil {
			t.Errorf("no %s finding for %s", want.findingType, want.entity)
			continue
		}
		if f.Severity != want.severity {
			t.Errorf("%s on %s: severity %s, want %s", want.findingType, want.entity, f.Severity, want.severity)
		}
		affected := false
		for _, impact := range f.Impacts {
			affected = affected || impact.ServiceName == want.service
			if last := impact.Path[len(impact.Path)-1]; want.findingType != analysis.TypeConcentration && last.Name != want.entity {
				t.Errorf("%s on %s: path ends at %s", want.findingType, want.entity, last.Name)
			}
		}
		if !affected {
			t.Errorf("%s on %s does not affect %s", want.findingType, want.entity, want.service)
		}
	}

	// The ledger breach reaches customers, and names the tolerance it breaks.
	ledger := find(got.Result, analysis.TypeRecoveryExceeds, "Core banking ledger")
	if ledger != nil {
		if len(ledger.CustomerSegments) == 0 {
			t.Error("ledger breach names no customer segments")
		}
		if tol := ledger.Impacts[0].ToleranceSeconds; tol == nil || *tol != 4*3600 {
			t.Errorf("ledger breach tolerance = %v, want 4h", tol)
		}
	}
	// The card switch falls back to stand-in processing, so the ledger is not
	// a single point of failure for card payments.
	if spof := find(got.Result, analysis.TypeSinglePointOfFailure, "Core banking ledger"); spof != nil {
		for _, impact := range spof.Impacts {
			if impact.ServiceName == "Pay by debit card" {
				t.Error("ledger reported as a single point of failure for card payments despite the soft dependency")
			}
		}
	}

	// Before anything was recorded there is nothing to analyse.
	var before analysisResponse
	api.do(http.MethodGet, "/v1/analysis?valid_at=2020-01-01T00:00:00Z", viewerToken, nil, &before)
	if before.ServicesAnalysed != 0 || len(before.Findings) != 0 {
		t.Errorf("analysis before the data existed: %d services, %d findings", before.ServicesAnalysed, len(before.Findings))
	}
}

func TestSelfAssessmentExport(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	apply(t, st, tenantID, loadBank(t))
	api := newAPI(t, st, tenantID)

	api.expect(http.StatusUnauthorized, http.MethodPost, "/v1/self-assessment", "", nil)
	api.expect(http.StatusForbidden, http.MethodPost, "/v1/self-assessment", noRoleToken, nil)
	api.expect(http.StatusBadRequest, http.MethodPost, "/v1/self-assessment?format=pdf", viewerToken, nil)
	exports := `select count(*) from audit_log where action = 'self_assessment.export'`
	if n := count(t, st, tenantID, exports); n != 0 {
		t.Fatalf("refused exports were audited: %d", n)
	}

	req, _ := http.NewRequest(http.MethodPost, api.server.URL+"/v1/self-assessment", nil)
	req.Header.Set("Authorization", "Bearer "+viewerToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	page := string(raw)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("export: status %d, type %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, `attachment; filename="self-assessment-halden-vale-`) {
		t.Errorf("content disposition = %q", cd)
	}
	for _, want := range []string{
		"Firm</dt><dd>halden-vale<", "Make a payment", "Pay by debit card", "Withdraw cash",
		"Core banking ledger recovers more slowly than the impact tolerance",
		"View balance and transactions", // listed as not designated
		"by vera", "What this document does not cover",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("export does not mention %q", want)
		}
	}
	if strings.Contains(page, "<script") || strings.Contains(page, "http://") || strings.Contains(page, "https://") {
		t.Error("export is not self-contained")
	}

	var doc report.Assessment
	if status := api.do(http.MethodPost, "/v1/self-assessment?format=json", editorToken, nil, &doc); status != http.StatusOK {
		t.Fatalf("json export: status %d", status)
	}
	if len(doc.Services) != 3 || len(doc.NotDesignated) != 2 || doc.OpenProposals == 0 || doc.GeneratedBy != "ed@haldenvale.example" {
		t.Errorf("assessment: %d services, %d not designated, %d open proposals, by %q",
			len(doc.Services), len(doc.NotDesignated), doc.OpenProposals, doc.GeneratedBy)
	}
	for _, section := range doc.Services {
		if section.Mapped == 0 || len(section.Resources) == 0 || len(section.CustomerSegments) == 0 {
			t.Errorf("%s: %d mapped, %d resource groups, %d segments",
				section.Entry.ServiceName, section.Mapped, len(section.Resources), len(section.CustomerSegments))
		}
		if section.Attested > section.Mapped {
			t.Errorf("%s: %d attested of %d mapped", section.Entry.ServiceName, section.Attested, section.Mapped)
		}
	}
	if n := count(t, st, tenantID, exports); n != 2 {
		t.Errorf("audited exports = %d, want 2", n)
	}
}

func TestEndingDesignationEndsItsTolerances(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	apply(t, st, tenantID, loadBank(t))
	api := newAPI(t, st, tenantID)
	paymentsID := entityIDByKey(t, st, tenantID, "svc-outbound-payments")

	entry := api.registry(paymentsID)
	if entry.Designation == nil || len(entry.Tolerances) == 0 {
		t.Fatalf("payments service is not set up as designated with tolerances")
	}
	// An open tolerance proposal must not outlive the designation either.
	var proposal struct {
		ID string `json:"id"`
	}
	body := map[string]any{"service_id": paymentsID, "metric": "max_duration", "threshold": 7200, "rationale": "Tighten to two hours."}
	if status := api.do(http.MethodPost, "/v1/tolerances", editorToken, body, &proposal); status != http.StatusCreated {
		t.Fatalf("propose tolerance: status %d", status)
	}

	api.expect(http.StatusNoContent, http.MethodPost, "/v1/designations/"+entry.Designation.ID+"/end", approverToken,
		map[string]any{"note": "Service retired."})

	after := api.registry(paymentsID)
	if after.Designation != nil || len(after.Tolerances) != 0 || len(after.ProposedTolerances) != 0 {
		t.Errorf("after ending: designation %v, %d tolerances, %d proposals",
			after.Designation != nil, len(after.Tolerances), len(after.ProposedTolerances))
	}
	api.expect(http.StatusConflict, http.MethodPost, "/v1/tolerances/"+proposal.ID+"/approve", approverToken, nil)

	var got analysisResponse
	api.do(http.MethodGet, "/v1/analysis", viewerToken, nil, &got)
	if got.ServicesAnalysed != 2 || find(got.Result, analysis.TypeRecoveryExceeds, "Core banking ledger") != nil {
		t.Errorf("after ending: %d services analysed; ledger breach still reported: %v",
			got.ServicesAnalysed, find(got.Result, analysis.TypeRecoveryExceeds, "Core banking ledger") != nil)
	}
}
