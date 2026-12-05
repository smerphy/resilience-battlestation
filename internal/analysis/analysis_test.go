package analysis

import (
	"strings"
	"testing"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/graph"
)

func ptr(v float64) *float64 { return &v }

const hour = 3600.0

// fixture builds two services over shared infrastructure:
//
//	seg -> pay -> gateway -> hsm (strict)
//	                      -> ledger (strict) -> mainframe (manual failover 6h)
//	                                         -> person (strict)
//	              gateway -> cloud (automatic failover 2m)
//	seg -> cards -> switch -> ledger (soft)
//	                       -> processor (strict) -> cloud (strict)
func fixture() Input {
	now := time.Now()
	attested := graph.Attestation{Status: graph.AttestationCurrent}
	e := func(id, kind, pillar, name string) graph.Entity {
		return graph.Entity{ID: id, Kind: kind, Pillar: pillar, Name: name, Attributes: map[string]any{}, Attestation: attested}
	}
	entities := []graph.Entity{
		e("seg", "customer_segment", "customer", "Retail customers"),
		e("pay", "business_service", "business_service", "Payments"),
		e("cards", "business_service", "business_service", "Cards"),
		e("gateway", "application", "technology", "Gateway"),
		e("hsm", "application", "technology", "HSM"),
		e("ledger", "application", "technology", "Ledger"),
		e("mainframe", "compute", "technology", "Mainframe"),
		e("person", "person", "people", "Batch specialist"),
		e("switch", "application", "technology", "Card switch"),
		e("processor", "third_party", "third_party", "Card processor"),
		e("cloud", "third_party", "third_party", "Cloud"),
	}
	entities[10].Attributes["designated_ctp"] = true
	entities[4].Attestation = graph.Attestation{Status: graph.AttestationUnattested}

	n := 0
	rel := func(typ, src, dst, mode, sub string, failover *float64) graph.Relationship {
		n++
		return graph.Relationship{
			ID: "r" + string(rune('a'+n)), Type: typ, SourceID: src, TargetID: dst, PropagatesFailure: true,
			DependencyMode: mode, Substitutability: sub, FailoverSeconds: failover,
		}
	}
	relationships := []graph.Relationship{
		rel("consumes", "seg", "pay", "hard", "none", nil),
		rel("consumes", "seg", "cards", "hard", "none", nil),
		rel("depends_on", "pay", "gateway", "hard", "none", nil),
		rel("depends_on", "gateway", "hsm", "hard", "none", nil),
		rel("depends_on", "gateway", "ledger", "hard", "none", nil),
		rel("runs_on", "ledger", "mainframe", "hard", "manual", ptr(6*hour)),
		rel("operated_by", "ledger", "person", "hard", "none", nil),
		rel("supplied_by", "gateway", "cloud", "hard", "automatic", ptr(120)),
		rel("depends_on", "cards", "switch", "hard", "none", nil),
		rel("depends_on", "switch", "ledger", "soft", "none", nil),
		rel("supplied_by", "switch", "processor", "hard", "none", nil),
		rel("supplied_by", "processor", "cloud", "hard", "none", nil),
	}
	return Input{
		Projection: graph.NewProjection(now, now, entities, relationships),
		Services: []Service{
			{ID: "pay", Name: "Payments", MaxDurationSeconds: ptr(4 * hour)},
			{ID: "cards", Name: "Cards", MaxDurationSeconds: ptr(2 * hour)},
		},
		Recovery: map[string]Recovery{
			"gateway": {RTOSeconds: 0.5 * hour, DemonstratedSeconds: ptr(0.75 * hour)},
			"ledger":  {RTOSeconds: 6 * hour, DemonstratedSeconds: ptr(7.5 * hour)},
			"hsm":     {RTOSeconds: 24 * hour},
			"switch":  {RTOSeconds: 1 * hour},
		},
	}
}

func byID(r Result) map[string]Finding {
	m := make(map[string]Finding, len(r.Findings))
	for _, f := range r.Findings {
		m[f.ID] = f
	}
	return m
}

func services(f Finding) string {
	var names []string
	for _, i := range f.Impacts {
		names = append(names, i.ServiceName)
	}
	return strings.Join(names, ",")
}

func TestRunFindings(t *testing.T) {
	result := Run(fixture())
	got := byID(result)

	want := map[string]struct {
		severity string
		services string
	}{
		// Strict resources. The cloud is strict for Cards only (through the
		// processor); for Payments the gateway fails over automatically.
		"single_point_of_failure:gateway":   {SeverityMedium, "Payments"},
		"single_point_of_failure:hsm":       {SeverityMedium, "Payments"},
		"single_point_of_failure:ledger":    {SeverityMedium, "Payments"},
		"single_point_of_failure:switch":    {SeverityMedium, "Cards"},
		"single_point_of_failure:processor": {SeverityMedium, "Cards"},
		"single_point_of_failure:cloud":     {SeverityMedium, "Cards"},
		"key_person_dependency:person":      {SeverityHigh, "Payments"},
		// Measured breach is critical; a target that would breach is high.
		"recovery_exceeds_tolerance:ledger": {SeverityCritical, "Payments"},
		"recovery_exceeds_tolerance:hsm":    {SeverityHigh, "Payments"},
		// Missed its own objective but still inside the tolerance.
		"recovery_not_demonstrated:gateway": {SeverityMedium, "Payments"},
		// 6h manual failover against a 4h tolerance.
		"failover_exceeds_tolerance:rg": {SeverityHigh, "Payments"},
		// Third parties on a strict path with no objective.
		"no_recovery_objective:processor": {SeverityLow, "Cards"},
		"no_recovery_objective:cloud":     {SeverityLow, "Cards"},
		// Reached by both services, and a designated critical third party.
		"concentration:cloud": {SeverityHigh, "Cards,Payments"},
		// One of five entities under Payments is unattested.
		"unattested_map:pay": {SeverityLow, "Payments"},
	}
	for id, w := range want {
		f, ok := got[id]
		if !ok {
			t.Errorf("missing finding %s", id)
			continue
		}
		if f.Severity != w.severity || services(f) != w.services {
			t.Errorf("%s: severity %s services %q, want %s %q", id, f.Severity, services(f), w.severity, w.services)
		}
		if f.Title == "" || f.Detail == "" {
			t.Errorf("%s: missing title or detail: %+v", id, f)
		}
		if len(f.CustomerSegments) != 1 || f.CustomerSegments[0] != "Retail customers" {
			t.Errorf("%s: customer segments %v", id, f.CustomerSegments)
		}
	}
	for id := range got {
		if _, ok := want[id]; !ok {
			t.Errorf("unexpected finding %s: %+v", id, got[id])
		}
	}

	if result.ServicesAnalysed != 2 || result.BySeverity[SeverityCritical] != 1 || result.ByType[TypeSinglePointOfFailure] != 6 {
		t.Errorf("summary: %+v", result)
	}
	if result.Findings[0].ID != "recovery_exceeds_tolerance:ledger" {
		t.Errorf("most severe finding first, got %s", result.Findings[0].ID)
	}
}

func TestFindingDetailsAndPaths(t *testing.T) {
	got := byID(Run(fixture()))

	path := func(i Impact) string {
		var names []string
		for _, s := range i.Path {
			names = append(names, s.Name)
		}
		return strings.Join(names, " > ")
	}

	hsm := got["single_point_of_failure:hsm"]
	if p := path(hsm.Impacts[0]); p != "Payments > Gateway > HSM" {
		t.Errorf("HSM path: %s", p)
	}
	ledger := got["recovery_exceeds_tolerance:ledger"]
	if !strings.Contains(ledger.Detail, "7 h 30 min") || !strings.Contains(ledger.Detail, "6 h") ||
		*ledger.Impacts[0].ToleranceSeconds != 4*hour {
		t.Errorf("ledger detail: %q %+v", ledger.Detail, ledger.Impacts[0])
	}
	failover := got["failover_exceeds_tolerance:rg"]
	if p := path(failover.Impacts[0]); p != "Payments > Gateway > Ledger > Mainframe" || !strings.Contains(failover.Detail, "manual substitute in 6 h") {
		t.Errorf("failover: %s / %q", p, failover.Detail)
	}
	cloud := got["concentration:cloud"]
	for _, want := range []string{"2 of 2", "designated critical third party", "fourth party, reached through Card processor"} {
		if !strings.Contains(cloud.Detail, want) {
			t.Errorf("concentration detail %q lacks %q", cloud.Detail, want)
		}
	}
}

func TestRunEdgeCases(t *testing.T) {
	in := fixture()

	// Without a duration tolerance there is nothing to compare recovery with.
	in.Services[0].MaxDurationSeconds = nil
	got := byID(Run(in))
	for _, id := range []string{"recovery_exceeds_tolerance:hsm", "failover_exceeds_tolerance:rg"} {
		if _, ok := got[id]; ok {
			t.Errorf("%s reported without a tolerance", id)
		}
	}
	if _, ok := got["recovery_not_demonstrated:ledger"]; !ok {
		t.Error("ledger's missed objective should still be reported")
	}

	// A service missing from the projection is skipped, not analysed.
	in.Services = append(in.Services, Service{ID: "ghost", Name: "Ghost"})
	if n := Run(in).ServicesAnalysed; n != 2 {
		t.Errorf("services analysed = %d, want 2", n)
	}

	// No services, no findings.
	if r := Run(Input{Projection: in.Projection}); len(r.Findings) != 0 || r.Findings == nil {
		t.Errorf("empty run: %+v", r)
	}

	// The run is deterministic.
	a, b := Run(fixture()), Run(fixture())
	for i := range a.Findings {
		if a.Findings[i].ID != b.Findings[i].ID {
			t.Fatalf("order differs at %d: %s vs %s", i, a.Findings[i].ID, b.Findings[i].ID)
		}
	}
}
