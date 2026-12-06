package integration

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/incident"
	"github.com/smerphy/resilience-battlestation/internal/report"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

// raw sends a request and returns the status, headers and body.
func (c apiClient) raw(method, path, token string) (int, http.Header, []byte) {
	c.t.Helper()
	req, err := http.NewRequest(method, c.server.URL+path, nil)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, body
}

func provider(t *testing.T, tp report.ThirdParties, name string) report.ProviderRow {
	t.Helper()
	for _, p := range tp.Providers {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("no provider %s", name)
	return report.ProviderRow{}
}

func gapTypes(gaps []report.RegisterGap) map[string]string {
	out := map[string]string{}
	for _, g := range gaps {
		out[g.Type] = g.Severity
	}
	return out
}

func TestThirdPartyRegister(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	first := apply(t, st, tenantID, loadBank(t))
	if first.Arrangements.Created != 4 || first.FirmProfile.Created != 1 {
		t.Fatalf("first import: %+v", first)
	}
	// Importing again changes nothing.
	if again := apply(t, st, tenantID, loadBank(t)); again.Arrangements.Unchanged != 4 || again.FirmProfile.Unchanged != 1 || again.Changed() {
		t.Fatalf("second import: %+v", again)
	}
	api := newAPI(t, st, tenantID)
	get, post, put := http.MethodGet, http.MethodPost, http.MethodPut

	api.expect(http.StatusUnauthorized, get, "/v1/third-parties", "", nil)
	api.expect(http.StatusForbidden, get, "/v1/third-parties", noRoleToken, nil)

	var tp report.ThirdParties
	if status := api.do(get, "/v1/third-parties", viewerToken, nil, &tp); status != http.StatusOK {
		t.Fatalf("third parties: status %d", status)
	}
	if tp.Summary.Providers != 5 || tp.Summary.ActiveArrangements != 4 || tp.Summary.Material != 3 || tp.Summary.DesignatedCTPs != 1 {
		t.Errorf("summary: %+v", tp.Summary)
	}
	if tp.Summary.ServicesTotal != 3 || tp.Summary.ServicesExposed != 3 {
		t.Errorf("exposure: %+v", tp.Summary)
	}

	// The gateway cannot be substituted and has no exit plan.
	gateway := provider(t, tp, "Kestrel Scheme Connect")
	if got := gapTypes(gateway.Gaps); got[report.GapNotSubstitutable] != "critical" || gateway.Level != report.LevelCritical {
		t.Errorf("gateway gaps: %v level %s", got, gateway.Level)
	}
	if len(gateway.Services) == 0 || !gateway.Direct || len(gateway.Arrangements) != 1 {
		t.Errorf("gateway: %+v", gateway)
	}
	// The ATM operator supports a service and is not on the register.
	atm := provider(t, tp, "Castlegate ATM Services")
	if got := gapTypes(atm.Gaps); len(atm.Arrangements) != 0 || (got[report.GapUnregistered] != "high" && got[report.GapUnregistered] != "medium") {
		t.Errorf("atm operator gaps: %v", got)
	}
	// The network supports important services and is marked not material; it
	// has no LEI.
	telco := provider(t, tp, "Brightline Networks")
	if got := gapTypes(telco.Gaps); got[report.GapNotMaterial] != "medium" || got[report.GapProviderIdentity] != "low" {
		t.Errorf("telco gaps: %v", got)
	}
	// The card processor's review date has passed, and it relies on the cloud.
	cards := provider(t, tp, "Orrin Card Services")
	if got := gapTypes(cards.Gaps); got[report.GapReviewOverdue] != "medium" || got[report.GapNoExitPlan] != "" {
		t.Errorf("card processor gaps: %v", got)
	}
	if len(cards.Subcontractors) != 1 || cards.Subcontractors[0].Name != "Stratus Cloud" || cards.Subcontractors[0].Rank != 2 {
		t.Errorf("card processor supply chain: %+v", cards.Subcontractors)
	}
	// The designated critical third party: every service relies on it, and
	// one other provider does too.
	if len(tp.CTPExposure) != 1 {
		t.Fatalf("ctp exposure: %+v", tp.CTPExposure)
	}
	ctp := tp.CTPExposure[0]
	if ctp.ProviderName != "Stratus Cloud" || len(ctp.Services) != 3 || ctp.Share != 1 || len(ctp.Through) != 1 || ctp.Through[0].Name != "Orrin Card Services" {
		t.Errorf("ctp exposure: %+v", ctp)
	}
	cloud := provider(t, tp, "Stratus Cloud")
	if got := gapTypes(cloud.Gaps); got[report.GapExitPlanUntested] != "low" || cloud.Level == report.LevelCritical {
		t.Errorf("cloud gaps: %v", got)
	}
	if len(tp.Countries) == 0 || tp.Countries[0].Country != "GB" || tp.Countries[0].Service != 4 {
		t.Errorf("countries: %+v", tp.Countries)
	}

	// Writing to the register.
	atmID := entityIDByKey(t, st, tenantID, "tp-atm-operator")
	ledgerID := entityIDByKey(t, st, tenantID, "app-core-ledger")
	body := map[string]any{
		"reference": "ATM-2024-002", "provider_entity_id": atmID, "title": "ATM maintenance", "owner": "Head of Branch Services",
		"start_date": "2024-01-01", "material": true, "materiality_rationale": "Cash withdrawal depends on it.",
		"last_assessed": time.Now().Format("2006-01-02"), "exit_plan": "tested", "exit_plan_tested_on": "2026-02-01",
		"substitutability": "easy", "alternative_providers": "yes", "reintegration": "easy", "discontinuation_impact": "medium",
	}
	api.expect(http.StatusForbidden, post, "/v1/arrangements", viewerToken, body)
	for field, bad := range map[string]any{
		"provider_entity_id": ledgerID, "reference": "has spaces", "start_date": "yesterday", "owner": " ",
		"substitutability": "impossible", "governing_law_country": "United Kingdom", "service_type": "Made up",
		"materiality_reasons": []string{"Because"}, "end_date": "2023-01-01", "audit_outcome": "satisfactory",
	} {
		invalid := map[string]any{}
		for k, v := range body {
			invalid[k] = v
		}
		invalid[field] = bad
		api.expect(http.StatusUnprocessableEntity, post, "/v1/arrangements", editorToken, invalid)
	}
	var created struct {
		ID string `json:"id"`
	}
	if status := api.do(post, "/v1/arrangements", editorToken, body, &created); status != http.StatusCreated {
		t.Fatalf("create arrangement: status %d", status)
	}
	api.expect(http.StatusConflict, post, "/v1/arrangements", editorToken, body)

	api.do(get, "/v1/third-parties", viewerToken, nil, &tp)
	if atm = provider(t, tp, "Castlegate ATM Services"); len(atm.Gaps) != 0 || atm.Level != report.LevelGood || len(atm.Arrangements) != 1 {
		t.Errorf("atm operator after registering: %+v", atm.Gaps)
	}
	// Terminating needs a reason, and takes the arrangement out of the count.
	body["status"] = "terminated"
	api.expect(http.StatusUnprocessableEntity, put, "/v1/arrangements/"+created.ID, editorToken, body)
	body["termination_reason"] = "Service brought in house."
	api.expect(http.StatusForbidden, put, "/v1/arrangements/"+created.ID, approverToken, body)
	api.expect(http.StatusOK, put, "/v1/arrangements/"+created.ID, editorToken, body)
	api.expect(http.StatusNotFound, put, "/v1/arrangements/"+atmID, editorToken, body)
	api.do(get, "/v1/third-parties", viewerToken, nil, &tp)
	if atm = provider(t, tp, "Castlegate ATM Services"); gapTypes(atm.Gaps)[report.GapUnregistered] == "" || tp.Summary.ActiveArrangements != 4 {
		t.Errorf("after termination: %v, %d active", gapTypes(atm.Gaps), tp.Summary.ActiveArrangements)
	}
	// The register did not exist in the past.
	var past report.ThirdParties
	api.do(get, "/v1/third-parties?valid_at=2020-01-01T00:00:00Z", viewerToken, nil, &past)
	if len(past.Providers) != 0 || past.Summary.ActiveArrangements != 0 {
		t.Errorf("register in 2020: %+v", past.Summary)
	}
	if n := count(t, st, tenantID, `select count(*) from audit_log where action in ('arrangement.create', 'arrangement.update')`); n != 6 {
		t.Errorf("%d arrangement audit entries, want 6", n)
	}

	// The firm profile.
	var firm store.FirmProfile
	if status := api.do(get, "/v1/firm-profile", viewerToken, nil, &firm); status != http.StatusOK || firm.LegalName != "Halden Vale Bank plc" || firm.FRN != "999001" {
		t.Fatalf("firm profile: %d %+v", status, firm)
	}
	api.expect(http.StatusForbidden, put, "/v1/firm-profile", viewerToken, firm)
	bad := firm
	bad.LEI = "TOO-SHORT"
	api.expect(http.StatusUnprocessableEntity, put, "/v1/firm-profile", editorToken, bad)
	firm.GroupFRN = "999002"
	api.expect(http.StatusOK, put, "/v1/firm-profile", editorToken, firm)

	var reference struct {
		ServiceTypes       []string `json:"service_types"`
		FunctionCategories []string `json:"function_categories"`
		Countries          []any    `json:"countries"`
	}
	api.do(get, "/v1/third-parties/reference", viewerToken, nil, &reference)
	if len(reference.ServiceTypes) != 38 || len(reference.FunctionCategories) != 69 || len(reference.Countries) != 249 {
		t.Errorf("reference lists: %d service types, %d categories, %d countries", len(reference.ServiceTypes), len(reference.FunctionCategories), len(reference.Countries))
	}
}

func TestRegulatoryExports(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	apply(t, st, tenantID, loadBank(t))
	api := newAPI(t, st, tenantID)
	get, post := http.MethodGet, http.MethodPost

	// The UK register of material third-party arrangements.
	api.expect(http.StatusForbidden, post, "/v1/third-parties/uk-register?format=json", noRoleToken, nil)
	api.expect(http.StatusBadRequest, post, "/v1/third-parties/uk-register?format=xlsx", viewerToken, nil)
	api.expect(http.StatusBadRequest, post, "/v1/third-parties/uk-register?format=json&submission=0", viewerToken, nil)
	var uk report.UKRegister
	if status := api.do(post, "/v1/third-parties/uk-register?format=json&submission=2", viewerToken, nil, &uk); status != http.StatusOK {
		t.Fatalf("uk register: status %d", status)
	}
	if len(uk.Header) != 6 || len(uk.Columns) != 46 || uk.Header[1].Value != "2" || uk.Header[4].Value != "999001" || uk.Header[5].Value != "N/A" {
		t.Errorf("uk register header %+v, %d columns", uk.Header, len(uk.Columns))
	}
	column := func(id string) int {
		for i, c := range uk.Columns {
			if c.ID == id {
				return i
			}
		}
		t.Fatalf("no column %s", id)
		return -1
	}
	// Three material arrangements, and one more row for the cloud provider
	// behind the card processor. The network contract is not material.
	if len(uk.Rows) != 4 {
		t.Fatalf("uk register: %d rows", len(uk.Rows))
	}
	seen := map[string]bool{}
	for _, row := range uk.Rows {
		key := row[column("2.01")] + " rank " + row[column("2.08")] + " " + row[column("2.02")]
		seen[key] = true
		if row[column("2.01")] == "PAY-2022-014" {
			for id, want := range map[string]string{
				"2.03": "SYNTHKESTREL00000000", "2.04": "Non-outsourcing", "2.06": "Non-cloud", "2.11": "9999-12-31", "2.12": "180", "2.13": "90",
				"2.14": "United Kingdom of Great Britain and Northern Ireland (the)", "3.04": "Yes", "3.15": "1450000",
				"4.02": "Non-satisfactory", "4.10": "No", "4.12": "Yes", "5.01": "Not substitutable", "5.02": "Impossible", "5.03": "High",
			} {
				if got := row[column(id)]; got != want {
					t.Errorf("gateway %s = %q, want %q", id, got, want)
				}
			}
			if !strings.Contains(row[column("3.05")], "Make a payment") {
				t.Errorf("gateway services: %q", row[column("3.05")])
			}
		}
	}
	for _, want := range []string{"CLD-2023-001 rank 1 Stratus Cloud", "PAY-2022-014 rank 1 Kestrel Scheme Connect", "CRD-2021-007 rank 1 Orrin Card Services", "CRD-2021-007 rank 2 Stratus Cloud"} {
		if !seen[want] {
			t.Errorf("uk register has no row %q: %v", want, seen)
		}
	}
	if len(uk.Issues) == 0 {
		t.Error("uk register reports nothing to complete")
	}
	status, header, body := api.raw(post, "/v1/third-parties/uk-register?format=csv", viewerToken)
	if status != http.StatusOK || !strings.HasPrefix(header.Get("Content-Type"), "text/csv") || !strings.Contains(header.Get("Content-Disposition"), "material-third-party-register-") {
		t.Fatalf("uk register csv: %d %v", status, header)
	}
	records, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
	if err != nil || len(records) != 6 || records[0][0] != "2.01" || records[1][0] != "Contractual Arrangement Reference Number" || len(records[2]) != 46 {
		t.Errorf("uk register csv: %v, %d records", err, len(records))
	}

	// The DORA register of information.
	api.expect(http.StatusBadRequest, post, "/v1/third-parties/dora-register", viewerToken, nil)
	var dora report.DORARegister
	if status := api.do(post, "/v1/third-parties/dora-register?format=json", viewerToken, nil, &dora); status != http.StatusOK {
		t.Fatalf("dora register: status %d", status)
	}
	tables := map[string]report.DORATable{}
	for _, table := range dora.Tables {
		tables[table.Code] = table
		for _, row := range table.Rows {
			if len(row) != len(table.Columns) {
				t.Errorf("%s: row of %d cells under %d columns", table.Code, len(row), len(table.Columns))
			}
		}
	}
	if len(dora.Tables) != 15 || dora.LEI != "SYNTHHALDENVALE00000" || dora.Blocking {
		t.Errorf("dora register: %d tables, lei %s, blocking %v", len(dora.Tables), dora.LEI, dora.Blocking)
	}
	if rows := tables["B_01.01"].Rows; len(rows) != 1 || rows[0][2] != "eba_GA:GB" || rows[0][3] != "eba_CT:x12" {
		t.Errorf("B_01.01: %v", rows)
	}
	if rows := tables["B_02.01"].Rows; len(rows) != 4 {
		t.Errorf("B_02.01: %d contracts", len(rows))
	}
	// All four providers, one identified by a company number.
	if rows := tables["B_05.01"].Rows; len(rows) != 4 {
		t.Errorf("B_05.01: %d providers", len(rows))
	} else {
		for _, row := range rows {
			if row[4] == "Brightline Networks" && (row[0] != "SYNTH-04417702" || row[1] != "eba_qCO:qx2003") {
				t.Errorf("telco identification: %v", row)
			}
			if row[4] == "Stratus Cloud" && (row[0] != "SYNTHSTRATUS00000000" || row[7] != "eba_GA:IE" || row[9] != "9200000" || row[10] != "SYNTHSTRATUSGRP00000") {
				t.Errorf("cloud provider: %v", row)
			}
		}
	}
	// The supply chain: each contract at rank 1, and the cloud behind the
	// card processor at rank 2.
	rank2 := 0
	for _, row := range tables["B_05.02"].Rows {
		if row[4] == "2" {
			rank2++
			if row[0] != "CRD-2021-007" || row[2] != "SYNTHSTRATUS00000000" || row[5] != "SYNTHORRIN0000000000" {
				t.Errorf("rank 2: %v", row)
			}
		} else if row[2] != row[5] {
			t.Errorf("rank 1 does not name the provider as recipient: %v", row)
		}
	}
	if rank2 != 1 || len(tables["B_05.02"].Rows) != 5 {
		t.Errorf("B_05.02: %d rows, %d at rank 2", len(tables["B_05.02"].Rows), rank2)
	}
	// Keys of the specific-information template are unique.
	keys := map[string]bool{}
	for _, row := range tables["B_02.02"].Rows {
		key := strings.Join([]string{row[0], row[1], row[2], row[4], row[5], row[12], row[14], row[15]}, "|")
		if keys[key] {
			t.Errorf("B_02.02 repeats key %s", key)
		}
		keys[key] = true
		if !strings.HasPrefix(row[4], "F") || !strings.HasPrefix(row[5], "eba_TA:S") {
			t.Errorf("B_02.02 row: %v", row)
		}
	}
	functions := map[string]bool{}
	critical := 0
	for _, row := range tables["B_06.01"].Rows {
		functions[row[0]] = true
		if row[4] == "eba_BT:x28" {
			critical++
		}
	}
	if critical != 3 {
		t.Errorf("B_06.01: %d critical functions, want 3", critical)
	}
	for _, row := range tables["B_02.02"].Rows {
		if !functions[row[4]] {
			t.Errorf("B_02.02 refers to function %s, which B_06.01 does not list", row[4])
		}
	}
	for _, row := range tables["B_07.01"].Rows {
		if row[0] == "PAY-2022-014" && (row[4] != "eba_ZZ:x959" || row[5] != "eba_ZZ:x965" || row[7] != "eba_BT:x29" || row[10] != "eba_BT:x29") {
			t.Errorf("gateway assessment: %v", row)
		}
	}

	status, header, body = api.raw(post, "/v1/third-parties/dora-register?format=zip", viewerToken)
	if status != http.StatusOK || header.Get("Content-Type") != "application/zip" {
		t.Fatalf("dora package: %d %v", status, header)
	}
	archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	root := ""
	for _, f := range archive.File {
		parts := strings.SplitN(f.Name, "/", 2)
		root = parts[0]
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, _ := io.ReadAll(rc)
		rc.Close()
		files[parts[1]] = string(content)
	}
	if !strings.HasPrefix(root, "SYNTHHALDENVALE00000.IND_GB_DORA010100_DORA_") || !strings.Contains(header.Get("Content-Disposition"), root+".zip") {
		t.Errorf("package name %q, header %q", root, header.Get("Content-Disposition"))
	}
	if len(files) != 19 || !strings.Contains(files["reports/parameters.csv"], "entityID,rs:SYNTHHALDENVALE00000.IND") ||
		!strings.Contains(files["reports/parameters.csv"], "baseCurrency,iso4217:GBP") ||
		!strings.Contains(files["reports/FilingIndicators.csv"], "B_99.01,true") ||
		!strings.HasPrefix(files["reports/b_02.01.csv"], "c0010,c0020,c0030,c0040,c0050\n") ||
		!strings.HasPrefix(files["reports/b_01.03.csv"], "c0010,c0020,c0030,c0040\n") {
		t.Errorf("package contents: %d files, parameters %q", len(files), files["reports/parameters.csv"])
	}

	if n := count(t, st, tenantID, `select count(*) from audit_log where action in ('third_party_register.export', 'dora_register.export')`); n != 4 {
		t.Errorf("%d export audit entries, want 4", n)
	}

	// The incident report form.
	gateway := entityIDByKey(t, st, tenantID, "tp-scheme-gateway")
	payments := entityIDByKey(t, st, tenantID, "svc-outbound-payments")
	ago := func(d time.Duration) string { return time.Now().Add(-d).UTC().Format(time.RFC3339) }
	var created struct {
		ID string `json:"id"`
	}
	api.do(post, "/v1/incidents", editorToken, map[string]any{
		"title": "Scheme gateway down", "description": "Outbound payments are queuing.", "severity": "sev1",
		"started_at": ago(2 * time.Hour), "entity_ids": []string{gateway},
	}, &created)
	inc := "/v1/incidents/" + created.ID
	api.expect(http.StatusNoContent, post, inc+"/services/"+payments+"/impact", editorToken, map[string]any{"level": "disrupted", "at": ago(2 * time.Hour)})
	api.expect(http.StatusBadRequest, post, inc+"/report-form?phase=weekly&format=json", viewerToken, nil)
	api.expect(http.StatusBadRequest, post, inc+"/report-form?phase=initial", viewerToken, nil)

	var form incident.Form
	if status := api.do(post, inc+"/report-form?phase=initial&format=json", viewerToken, nil, &form); status != http.StatusOK {
		t.Fatalf("report form: status %d", status)
	}
	if len(form.Fields) != 43 || form.Outstanding == 0 {
		t.Fatalf("report form: %d fields, %d outstanding", len(form.Fields), form.Outstanding)
	}
	field := func(f incident.Form, n int) incident.FormField { return f.Fields[n-1] }
	for n, want := range map[int]string{2: "Open", 6: "Scheme gateway down", 8: "High", 20: "Make a payment", 22: "Availability Loss - Total", 23: "Yes", 24: "50", 35: "Third Party", 36: "Kestrel Scheme Connect", 37: "SYNTHKESTREL00000000"} {
		if got := field(form, n); got.Value != want {
			t.Errorf("field %d (%s) = %q, want %q", n, got.Name, got.Value, want)
		}
	}
	// While open: no resolution time, and the final-only fields are not asked.
	if f := field(form, 17); f.State != incident.FieldNotApplicable || f.Value != "" {
		t.Errorf("time of resolution while open: %+v", f)
	}
	if f := field(form, 41); f.Requirement != incident.RequirementNone {
		t.Errorf("lessons at the initial phase: %+v", f)
	}
	if f := field(form, 1); f.Requirement != incident.RequirementRequired || f.State != incident.FieldToComplete {
		t.Errorf("authority: %+v", f)
	}
	if f := field(form, 20); f.Requirement != incident.RequirementOptional {
		t.Errorf("service name while open: %+v", f)
	}

	var final incident.Form
	api.do(post, inc+"/report-form?phase=final&format=json", viewerToken, nil, &final)
	if f := field(final, 41); f.Requirement != incident.RequirementRequired || f.State != incident.FieldToComplete {
		t.Errorf("lessons at the final phase: %+v", f)
	}
	if f := field(final, 10); f.State != incident.FieldNotApplicable {
		t.Errorf("planned actions at the final phase: %+v", f)
	}
	if final.Outstanding <= form.Outstanding {
		t.Errorf("final phase has %d outstanding, initial %d", final.Outstanding, form.Outstanding)
	}
	status, header, body = api.raw(post, inc+"/report-form?phase=intermediate&format=csv", viewerToken)
	records, err = csv.NewReader(bytes.NewReader(body)).ReadAll()
	if status != http.StatusOK || err != nil || len(records) != 44 || !strings.Contains(header.Get("Content-Disposition"), "incident-report-intermediate-") {
		t.Errorf("report form csv: %d %v %d records", status, err, len(records))
	}
	api.expect(http.StatusNotFound, post, "/v1/incidents/"+gateway+"/report-form?phase=initial&format=json", viewerToken, nil)
	_ = get
}
