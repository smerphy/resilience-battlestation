package simulation

import (
	"testing"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/analysis"
	"github.com/smerphy/resilience-battlestation/internal/graph"
)

func hours(h float64) *float64 { s := h * 3600; return &s }

type rel struct {
	source, target, mode, substitute string
	failover                         *float64
	relType                          string
}

func build(names []string, rels []rel) *graph.Projection {
	var entities []graph.Entity
	for _, name := range names {
		kind := "application"
		if name == "customers" {
			kind = "customer_segment"
		}
		entities = append(entities, graph.Entity{ID: name, Name: name, Kind: kind})
	}
	var relationships []graph.Relationship
	for i, r := range rels {
		if r.relType == "" {
			r.relType = "depends_on"
		}
		relationships = append(relationships, graph.Relationship{
			ID: string(rune('a' + i)), Type: r.relType, SourceID: r.source, TargetID: r.target, PropagatesFailure: true,
			DependencyMode: r.mode, Substitutability: r.substitute, FailoverSeconds: r.failover,
		})
	}
	now := time.Now()
	return graph.NewProjection(now, now, entities, relationships)
}

func outcome(t *testing.T, r Result, service string) Outcome {
	t.Helper()
	for _, o := range r.Outcomes {
		if o.ServiceID == service {
			return o
		}
	}
	t.Fatalf("no outcome for %s", service)
	return Outcome{}
}

func TestSimulation(t *testing.T) {
	p := build(
		[]string{"customers", "pay", "cards", "info", "untouched", "gateway", "ledger", "cluster-a", "cluster-b", "cloud", "mainframe", "switch", "reports", "other"},
		[]rel{
			{source: "customers", target: "pay", mode: "hard", substitute: "none", relType: "consumes"},
			{source: "pay", target: "gateway", mode: "hard", substitute: "none"},
			{source: "gateway", target: "ledger", mode: "hard", substitute: "none"},
			// The gateway runs on two clusters that share a cloud provider.
			{source: "gateway", target: "cluster-a", mode: "hard", substitute: "automatic", failover: hours(0.1), relType: "runs_on"},
			{source: "gateway", target: "cluster-b", mode: "hard", substitute: "automatic", failover: hours(0.1), relType: "runs_on"},
			{source: "cluster-a", target: "cloud", mode: "hard", substitute: "none"},
			{source: "cluster-b", target: "cloud", mode: "hard", substitute: "none"},
			// The ledger's recovery site is not mapped.
			{source: "ledger", target: "mainframe", mode: "hard", substitute: "manual", failover: hours(6), relType: "runs_on"},
			{source: "cards", target: "switch", mode: "hard", substitute: "none"},
			{source: "switch", target: "ledger", mode: "soft", substitute: "none"},
			{source: "info", target: "reports", mode: "hard", substitute: "none"},
			{source: "untouched", target: "other", mode: "hard", substitute: "none"},
			// A cycle must not hang or fail the simulation.
			{source: "other", target: "untouched", mode: "hard", substitute: "none"},
		})
	services := []analysis.Service{
		{ID: "pay", Name: "pay", MaxDurationSeconds: hours(4)},
		{ID: "cards", Name: "cards", MaxDurationSeconds: hours(2)},
		{ID: "info", Name: "info"},
		{ID: "untouched", Name: "untouched", MaxDurationSeconds: hours(1)},
	}
	recovery := map[string]analysis.Recovery{
		"ledger":    {RTOSeconds: 6 * 3600, DemonstratedSeconds: hours(7.5)},
		"cluster-a": {RTOSeconds: 3600},
		"cloud":     {RTOSeconds: 8 * 3600},
	}
	run := func(assumed *float64, failed ...string) Result {
		return Run(Input{Projection: p, Services: services, Recovery: recovery, Failed: failed, AssumedOutageSeconds: assumed})
	}

	t.Run("one alternative fails", func(t *testing.T) {
		r := run(nil, "cluster-a")
		pay := outcome(t, r, "pay")
		if pay.Status != StatusWithinTolerance || *pay.DisruptionSeconds != 360 {
			t.Errorf("pay: %+v", pay)
		}
		if len(pay.Path) != 3 || pay.Path[2].ID != "cluster-a" || len(pay.CustomerSegments) != 1 {
			t.Errorf("path %v, segments %v", pay.Path, pay.CustomerSegments)
		}
		if got := outcome(t, r, "cards").Status; got != StatusUnaffected {
			t.Errorf("cards: %s", got)
		}
		if r.EntitiesDown != 4 || r.Worst() != StatusWithinTolerance { // cluster-a, gateway, pay, customers
			t.Errorf("down %d, worst %s", r.EntitiesDown, r.Worst())
		}
	})

	t.Run("substitute shares the cause", func(t *testing.T) {
		r := run(nil, "cloud")
		pay := outcome(t, r, "pay")
		if pay.Status != StatusBreach || *pay.DisruptionSeconds != 8*3600 {
			t.Fatalf("pay: %+v", pay)
		}
		if last := pay.Path[len(pay.Path)-1]; last.ID != "cloud" {
			t.Errorf("path ends at %s", last.ID)
		}
		if len(pay.Notes) != 2 { // untested objective, and the alternatives failing together
			t.Errorf("notes: %q", pay.Notes)
		}
	})

	t.Run("tested recovery time and soft dependency", func(t *testing.T) {
		r := run(nil, "ledger")
		if pay := outcome(t, r, "pay"); pay.Status != StatusBreach || *pay.DisruptionSeconds != 7.5*3600 || len(pay.Notes) != 0 {
			t.Errorf("pay: %+v", pay)
		}
		cards := outcome(t, r, "cards")
		if cards.Status != StatusDegraded || cards.DisruptionSeconds != nil || cards.Path[len(cards.Path)-1].ID != "ledger" {
			t.Errorf("cards: %+v", cards)
		}
		if r.Outcomes[0].ServiceID != "pay" || r.ByStatus[StatusUnaffected] != 2 {
			t.Errorf("order %v, counts %v", r.Outcomes[0].ServiceID, r.ByStatus)
		}
	})

	t.Run("unmapped substitute is assumed to work", func(t *testing.T) {
		pay := outcome(t, run(nil, "mainframe"), "pay")
		// How long the mainframe is down is unknown, but the failover is not.
		if pay.Status != StatusBreach || *pay.DisruptionSeconds != 6*3600 || len(pay.Notes) != 2 {
			t.Fatalf("pay with no recovery time for the mainframe: %+v", pay)
		}
		if info := outcome(t, run(nil, "reports"), "info"); info.Status != StatusUndetermined || info.DisruptionSeconds != nil {
			t.Errorf("unknown outage: %+v", info)
		}
		pay = outcome(t, run(hours(48), "mainframe"), "pay")
		if pay.Status != StatusBreach || *pay.DisruptionSeconds != 6*3600 || len(pay.Notes) != 1 {
			t.Errorf("pay with an assumed outage: %+v", pay)
		}
	})

	t.Run("assumed outage overrides recovery times", func(t *testing.T) {
		pay := outcome(t, run(hours(1), "ledger"), "pay")
		if pay.Status != StatusWithinTolerance || *pay.DisruptionSeconds != 3600 {
			t.Errorf("pay: %+v", pay)
		}
	})

	t.Run("several failures take the longest", func(t *testing.T) {
		pay := outcome(t, run(nil, "cluster-a", "ledger", "ledger", "no-such-entity"), "pay")
		if pay.Status != StatusBreach || *pay.DisruptionSeconds != 7.5*3600 || pay.Path[len(pay.Path)-1].ID != "ledger" {
			t.Errorf("pay: %+v", pay)
		}
	})

	t.Run("no tolerance and no failure", func(t *testing.T) {
		info := outcome(t, run(hours(1), "reports"), "info")
		if info.Status != StatusUndetermined || *info.DisruptionSeconds != 3600 || len(info.Notes) != 1 {
			t.Errorf("info: %+v", info)
		}
		r := run(nil)
		if r.Worst() != StatusUnaffected || r.EntitiesDown != 0 || len(r.Outcomes) != 4 {
			t.Errorf("nothing failed: %+v", r)
		}
		if got := outcome(t, run(hours(2), "other"), "untouched"); got.Status != StatusBreach {
			t.Errorf("cycle: %+v", got)
		}
	})
}
