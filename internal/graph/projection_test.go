package graph

import (
	"testing"
	"time"
)

func testProjection() *Projection {
	now := time.Now()
	entities := []Entity{
		{ID: "seg", Kind: "customer_segment", Name: "Retail"},
		{ID: "svc", Kind: "business_service", Name: "Payments"},
		{ID: "app", Kind: "application", Name: "Gateway"},
		{ID: "db", Kind: "datastore", Name: "Ledger"},
		{ID: "cache", Kind: "datastore", Name: "Cache"},
		{ID: "team", Kind: "team", Name: "Payments Ops"},
	}
	rel := func(id, typ, src, dst, mode string, propagates bool) Relationship {
		return Relationship{ID: id, Type: typ, SourceID: src, TargetID: dst, DependencyMode: mode, PropagatesFailure: propagates}
	}
	relationships := []Relationship{
		rel("r1", "consumes", "seg", "svc", "hard", true),
		rel("r2", "depends_on", "svc", "app", "hard", true),
		rel("r3", "depends_on", "app", "db", "hard", true),
		rel("r4", "depends_on", "app", "cache", "soft", true),
		rel("r5", "owned_by", "app", "team", "hard", false),
		// Cycle back to the application.
		rel("r6", "depends_on", "db", "app", "hard", true),
		// Dangling edge to an entity outside the projection.
		rel("r7", "depends_on", "app", "missing", "hard", true),
	}
	return NewProjection(now, now, entities, relationships)
}

func reachedByID(rs []Reached) map[string]Reached {
	m := make(map[string]Reached, len(rs))
	for _, r := range rs {
		m[r.Entity.ID] = r
	}
	return m
}

func TestTraverseDependencies(t *testing.T) {
	got := reachedByID(testProjection().Traverse("svc", Dependencies, 0))

	want := map[string]Reached{
		"app":   {Depth: 1, HardPath: true},
		"db":    {Depth: 2, HardPath: true},
		"cache": {Depth: 2, HardPath: false},
	}
	if len(got) != len(want) {
		t.Fatalf("reached %d entities, want %d: %+v", len(got), len(want), got)
	}
	for id, w := range want {
		g, ok := got[id]
		if !ok {
			t.Errorf("%s not reached", id)
			continue
		}
		if g.Depth != w.Depth || g.HardPath != w.HardPath {
			t.Errorf("%s: depth=%d hard=%v, want depth=%d hard=%v", id, g.Depth, g.HardPath, w.Depth, w.HardPath)
		}
	}
	if _, ok := got["team"]; ok {
		t.Error("non-propagating relationship was followed")
	}
}

func TestTraverseDependents(t *testing.T) {
	got := reachedByID(testProjection().Traverse("db", Dependents, 0))
	for id, depth := range map[string]int{"app": 1, "svc": 2, "seg": 3} {
		if g, ok := got[id]; !ok || g.Depth != depth {
			t.Errorf("%s: got %+v, want depth %d", id, g, depth)
		}
	}
	if _, ok := got["db"]; ok {
		t.Error("start entity included despite cycle")
	}
}

func TestTraverseMaxDepthAndOrdering(t *testing.T) {
	got := testProjection().Traverse("seg", Dependencies, 2)
	if len(got) != 2 || got[0].Entity.ID != "svc" || got[1].Entity.ID != "app" {
		t.Fatalf("got %+v, want svc then app", got)
	}
}

func TestTraverseUnknownStart(t *testing.T) {
	if got := testProjection().Traverse("nope", Dependencies, 0); got != nil {
		t.Fatalf("got %+v, want nil", got)
	}
}

func TestDanglingRelationshipDropped(t *testing.T) {
	if n := len(testProjection().Relationships()); n != 6 {
		t.Fatalf("got %d relationships, want 6", n)
	}
}
