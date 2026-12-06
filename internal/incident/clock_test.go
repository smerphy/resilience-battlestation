package incident

import (
	"testing"
	"time"
)

func hours(h float64) *float64 { s := h * 3600; return &s }

func TestCompute(t *testing.T) {
	start := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	at := func(h float64) time.Time { return start.Add(time.Duration(h * float64(time.Hour))) }
	ptr := func(t time.Time) *time.Time { return &t }
	services := []Service{
		{ID: "pay", Name: "Payments", ToleranceSeconds: hours(4)},
		{ID: "card", Name: "Cards", ToleranceSeconds: hours(2)},
		{ID: "cash", Name: "Cash"},
		{ID: "loan", Name: "Loans", ToleranceSeconds: hours(8)},
		{ID: "save", Name: "Savings", ToleranceSeconds: hours(1)},
	}
	pos := Compute(Input{
		Now: at(3.5), Started: start, Services: services,
		Impacts: []Impact{
			// Two periods: 1h, then running for 2.5h. 3.5h of 4h used.
			{ServiceID: "pay", Level: LevelDisrupted, Start: at(0), End: ptr(at(1))},
			{ServiceID: "pay", Level: LevelDisrupted, Start: at(1), End: nil},
			// Degraded for an hour, then disrupted for 2.5h and restored: breached at 2h of disruption.
			{ServiceID: "card", Level: LevelDegraded, Start: at(0), End: ptr(at(0.5))},
			{ServiceID: "card", Level: LevelDisrupted, Start: at(0.5), End: ptr(at(3))},
			{ServiceID: "cash", Level: LevelDisrupted, Start: at(2), End: nil},
			{ServiceID: "loan", Level: LevelDegraded, Start: at(1), End: nil},
		},
		Predictions: []Prediction{{ServiceID: "save", Down: true}, {ServiceID: "pay", Down: true}},
	})
	got := map[string]Clock{}
	for _, c := range pos.Clocks {
		got[c.ServiceID] = c
	}
	if len(got) != 5 || pos.Worst != StateBreached || pos.WorstPredicted != StateBreached {
		t.Fatalf("position: %d clocks, worst %q, predicted %q", len(got), pos.Worst, pos.WorstPredicted)
	}
	if c := got["pay"]; c.State != StateApproaching || !c.Ongoing || !c.Confirmed || c.ElapsedSeconds != 3.5*3600 ||
		*c.RemainingSeconds != 1800 || !c.BreachAt.Equal(at(4)) || c.RestoredAt != nil {
		t.Errorf("pay: %+v", c)
	}
	if c := got["card"]; c.State != StateBreached || c.Ongoing || c.ElapsedSeconds != 2.5*3600 ||
		!c.BreachAt.Equal(at(2.5)) || !c.RestoredAt.Equal(at(3)) || !c.DisruptedSince.Equal(at(0.5)) {
		t.Errorf("card: %+v", c)
	}
	if c := got["cash"]; c.State != StateNoTolerance || !c.Ongoing || c.RemainingSeconds != nil {
		t.Errorf("cash: %+v", c)
	}
	if c := got["loan"]; c.State != StateDegraded || c.Ongoing || c.ElapsedSeconds != 0 {
		t.Errorf("loan: %+v", c)
	}
	// An unconfirmed prediction is timed from the start of the incident.
	if c := got["save"]; c.Confirmed || c.State != StateBreached || c.ElapsedSeconds != 3.5*3600 || !c.Ongoing {
		t.Errorf("save: %+v", c)
	}
	if pos.Clocks[0].ServiceID != "card" || pos.Clocks[4].ServiceID != "save" {
		t.Errorf("order: %s first, %s last", pos.Clocks[0].ServiceID, pos.Clocks[4].ServiceID)
	}

	// Once resolved, a prediction stops at the resolution.
	resolved := at(0.5)
	pos = Compute(Input{Now: at(9), Started: start, Resolved: &resolved, Services: services,
		Predictions: []Prediction{{ServiceID: "save", Down: true}, {ServiceID: "loan"}}})
	if c := pos.Clocks[0]; c.ServiceID != "save" || c.State != StateWithin || c.Ongoing || c.ElapsedSeconds != 1800 || c.BreachAt != nil {
		t.Errorf("resolved prediction: %+v", c)
	}
	if c := pos.Clocks[1]; c.State != StateDegraded || pos.Worst != "" || pos.WorstPredicted != StateWithin {
		t.Errorf("resolved degraded: %+v, %+v", c, pos)
	}
}

func TestAddWorkingDays(t *testing.T) {
	friday := time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC)
	if got := AddWorkingDays(friday, 1); got.Weekday() != time.Monday || got.Day() != 7 {
		t.Errorf("one working day after Friday = %s", got)
	}
	if got := AddWorkingDays(friday, 30); got.Format("2006-01-02") != "2027-01-15" {
		t.Errorf("thirty working days after 4 Dec 2026 = %s", got.Format("2006-01-02"))
	}
}
