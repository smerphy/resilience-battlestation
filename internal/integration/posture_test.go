package integration

import (
	"net/http"
	"testing"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/incident"
	"github.com/smerphy/resilience-battlestation/internal/report"
)

func servicePosture(t *testing.T, p report.Posture, name string) report.ServicePosture {
	t.Helper()
	for _, s := range p.Services {
		if s.Entry.ServiceName == name {
			return s
		}
	}
	t.Fatalf("no posture for %s", name)
	return report.ServicePosture{}
}

func TestPosture(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	apply(t, st, tenantID, loadBank(t))
	api := newAPI(t, st, tenantID)
	get, post := http.MethodGet, http.MethodPost

	api.expect(http.StatusUnauthorized, get, "/v1/posture", "", nil)
	api.expect(http.StatusForbidden, get, "/v1/posture", noRoleToken, nil)
	api.expect(http.StatusBadRequest, get, "/v1/posture?known_at=2026-01-01T00:00:00Z", viewerToken, nil)

	var p report.Posture
	if status := api.do(get, "/v1/posture", viewerToken, nil, &p); status != http.StatusOK {
		t.Fatalf("posture: status %d", status)
	}
	// Three services are approved; the rest are listed as not designated.
	if len(p.Services) != 3 || len(p.NotDesignated) == 0 {
		t.Fatalf("%d services, %d not designated", len(p.Services), len(p.NotDesignated))
	}

	pay := servicePosture(t, p, "Make a payment")
	if pay.ToleranceSeconds == nil || *pay.ToleranceSeconds != 4*3600 || pay.Signals.Tolerance.Level != report.LevelGood || pay.Signals.Tolerance.Label != "4h" {
		t.Errorf("payments tolerance: %v %+v", pay.ToleranceSeconds, pay.Signals.Tolerance)
	}
	// The ledger's recovery time is a critical finding, with no action yet.
	if pay.Signals.Vulnerabilities.Level != report.LevelCritical || pay.Signals.Remediation.Level != report.LevelWarning || pay.Overall != report.LevelCritical {
		t.Errorf("payments signals: %+v overall %s", pay.Signals, pay.Overall)
	}
	if pay.Signals.Testing.Label != "Not tested" || pay.Signals.Incidents.Level != report.LevelNone {
		t.Errorf("payments testing %+v incidents %+v", pay.Signals.Testing, pay.Signals.Incidents)
	}
	if len(pay.CustomerSegments) == 0 || pay.Mapped == 0 || len(pay.Chain) < 3 {
		t.Errorf("payments: %d segments, %d mapped, %d stages", len(pay.CustomerSegments), pay.Mapped, len(pay.Chain))
	}
	var ledger *report.ChainItem
	total := 0
	for _, stage := range pay.Chain {
		total += len(stage.Items)
		for i, item := range stage.Items {
			if item.Name == "Core banking ledger" {
				if stage.Code != "technology" {
					t.Errorf("ledger is in stage %s", stage.Code)
				}
				ledger = &stage.Items[i]
			}
		}
	}
	if total != pay.Mapped {
		t.Errorf("chain holds %d items, mapped %d", total, pay.Mapped)
	}
	if ledger == nil || ledger.Level != report.LevelCritical || len(ledger.Notes) == 0 || ledger.Failing {
		t.Fatalf("ledger chain item: %+v", ledger)
	}

	// The cloud provider is shared, and reported once with every service on it.
	var cloud *report.SharedDependency
	for i, s := range p.Shared {
		if len(s.Services) < 2 {
			t.Errorf("%s is listed as shared by %d services", s.Name, len(s.Services))
		}
		if s.Name == "Stratus Cloud" {
			cloud = &p.Shared[i]
		}
	}
	if cloud == nil || cloud.Level != report.LevelCritical {
		t.Errorf("Stratus Cloud shared dependency: %+v", cloud)
	}

	// An open incident on the ledger shows on the board with its clock.
	ledgerID := entityIDByKey(t, st, tenantID, "app-core-ledger")
	payments := entityIDByKey(t, st, tenantID, "svc-outbound-payments")
	started := time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339)
	var created struct {
		ID string `json:"id"`
	}
	body := map[string]any{"title": "Core ledger unavailable", "severity": "sev1", "started_at": started, "entity_ids": []string{ledgerID}}
	if status := api.do(post, "/v1/incidents", editorToken, body, &created); status != http.StatusCreated {
		t.Fatalf("create incident: status %d", status)
	}
	api.do(get, "/v1/posture", viewerToken, nil, &p)
	pay = servicePosture(t, p, "Make a payment")
	if len(pay.Incidents) != 1 || pay.Incidents[0].Clock.Confirmed || pay.Signals.Incidents.Label != "Impact predicted" {
		t.Fatalf("predicted incident: %+v %+v", pay.Incidents, pay.Signals.Incidents)
	}
	failing := false
	for _, stage := range pay.Chain {
		for _, item := range stage.Items {
			failing = failing || (item.ID == ledgerID && item.Failing)
		}
	}
	if !failing {
		t.Error("ledger is not marked as failing during the incident")
	}

	api.expect(http.StatusNoContent, post, "/v1/incidents/"+created.ID+"/services/"+payments+"/impact", editorToken, map[string]any{"level": "disrupted", "at": started})
	p = report.Posture{}
	api.do(get, "/v1/posture", viewerToken, nil, &p)
	pay = servicePosture(t, p, "Make a payment")
	if c := pay.Incidents[0].Clock; !c.Confirmed || c.State != incident.StateApproaching || pay.Signals.Incidents.Level != report.LevelCritical {
		t.Errorf("confirmed incident: %+v %+v", c, pay.Signals.Incidents)
	}

	// Before anything was recorded the board is empty.
	p = report.Posture{}
	api.do(get, "/v1/posture?valid_at=2020-01-01T00:00:00Z", viewerToken, nil, &p)
	if len(p.Services) != 0 || len(p.Shared) != 0 {
		t.Errorf("posture before the data existed: %d services, %d shared", len(p.Services), len(p.Shared))
	}
}
