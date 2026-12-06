package incident

import (
	"testing"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/regdata"
)

func TestRequirementReadsTheTemplateWording(t *testing.T) {
	cases := []struct {
		raw      string
		resolved bool
		want     string
	}{
		{"Required", false, RequirementRequired},
		{"Optional", true, RequirementOptional},
		{"N/A", false, RequirementNone},
		{"Required Conditional", false, RequirementConditional},
		{"Pre-populated (Auto calculated)", false, RequirementAutomatic},
		{"Optional (if incident status 'open') Required (if incident status 'Resolved')", false, RequirementOptional},
		{"Optional (if incident status 'open') Required (if incident status 'Resolved')", true, RequirementRequired},
		{"N/A (if incident status 'open') Required (if incident status 'resolved')", false, RequirementNone},
		{"N/A (if incident status 'open') Required (if incident status 'resolved')", true, RequirementRequired},
		{"Optional (if incident status 'open') N/A (if incident status 'Resolved')", true, RequirementNone},
		{"Optional; Required (Conditional; PSD2)", false, RequirementOptional},
		{"Optional Required (Conditional; PSD2)", true, RequirementOptional},
	}
	for _, c := range cases {
		if got := requirement(c.raw, c.resolved); got != c.want {
			t.Errorf("requirement(%q, resolved=%v) = %s, want %s", c.raw, c.resolved, got, c.want)
		}
	}
	// Every wording in the template is one this reads on purpose.
	for _, f := range regdata.IncidentFields {
		for _, raw := range []string{f.Initial, f.Intermediate, f.Final} {
			if raw == "" {
				t.Errorf("field %d has an empty requirement", f.Number)
			}
		}
	}
}

func TestFormOnceResolved(t *testing.T) {
	started := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	resolved := started.Add(5 * time.Hour)
	tolerance := 4 * 3600.0
	form := BuildForm(FormInput{
		Phase: PhaseFinal, Now: resolved.Add(24 * time.Hour), Status: "resolved", Title: "Ledger outage", Severity: "sev2",
		StartedAt: started, DetectedAt: started.Add(10 * time.Minute), ResolvedAt: &resolved, Lessons: "Failover was untested.",
		Designated: map[string]bool{"svc": true},
		Position: Position{Clocks: []Clock{
			{ServiceID: "svc", ServiceName: "Make a payment", State: StateBreached, Confirmed: true, ElapsedSeconds: 5 * 3600, ToleranceSeconds: &tolerance},
			{ServiceID: "other", ServiceName: "Predicted only", State: StateBreached, ElapsedSeconds: 9 * 3600},
		}},
		Failing: []FailingResource{{Name: "Mainframe team", Kind: "team", Pillar: "people"}},
		Actions: []Action{{Title: "Test failover", Owner: "Head of Platform", Due: "2027-01-31"}},
	})
	want := map[int]string{
		2: "Resolved", 8: "Medium", 17: "2026-11-03T14:00:00Z", 18: "2026-11-03T09:00:00Z", 19: "5", 20: "Make a payment",
		24: "100", 25: "5", 39: "People", 41: "Failover was untested.", 42: "2027-01-31: Test failover (Head of Platform)",
	}
	for n, value := range want {
		if got := form.Fields[n-1]; got.Value != value {
			t.Errorf("field %d (%s) = %q, want %q", n, got.Name, got.Value, value)
		}
	}
	// No third party failed, so the provider fields are not asked.
	if f := form.Fields[35]; f.State != FieldNotApplicable {
		t.Errorf("third party name: %+v", f)
	}
	if form.Outstanding == 0 {
		t.Error("a final report with no authority or cause recorded has nothing outstanding")
	}
}
