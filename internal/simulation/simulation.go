// Package simulation works out what happens to important business services
// when a chosen set of entities fails together. It is pure: the same inputs
// always give the same result.
//
// Failure model. A relationship reads "source relies on target".
//   - hard, no substitute: the source is down for as long as the target is.
//   - hard, with a substitute: relationships of one type from one source that
//     have a substitute are alternatives to each other. While one of them is
//     still up the source is down only for the failover time. If they are all
//     down the substitute has failed too, and the source is down until the
//     first of them recovers.
//   - soft: the source is degraded but keeps working.
//
// An entity that fails stays down for the scenario's assumed outage, or else
// its recovery time as last tested, or else its recovery objective. With none
// of these the length of the disruption is unknown.
package simulation

import (
	"math"
	"sort"

	"github.com/smerphy/resilience-battlestation/internal/analysis"
	"github.com/smerphy/resilience-battlestation/internal/graph"
)

// Outcome statuses, worst first.
const (
	// StatusBreach: the service is down for longer than its impact tolerance.
	StatusBreach = "breach"
	// StatusUndetermined: the service is down, and either how long for is
	// unknown or it has no tolerance to compare against.
	StatusUndetermined = "undetermined"
	// StatusWithinTolerance: the service is down but recovers within tolerance.
	StatusWithinTolerance = "within_tolerance"
	// StatusDegraded: the service keeps running with something it uses missing.
	StatusDegraded = "degraded"
	// StatusUnaffected: nothing the service relies on is touched.
	StatusUnaffected = "unaffected"
)

var statusRank = map[string]int{
	StatusBreach: 0, StatusUndetermined: 1, StatusWithinTolerance: 2, StatusDegraded: 3, StatusUnaffected: 4,
}

// Input is everything a simulation reads.
type Input struct {
	Projection *graph.Projection
	Services   []analysis.Service
	Recovery   map[string]analysis.Recovery
	// Failed are the IDs of the entities that fail at the same moment.
	Failed []string
	// AssumedOutageSeconds, when set, is how long every failed entity stays
	// down, in place of its own recovery time.
	AssumedOutageSeconds *float64
}

// Outcome is what the scenario does to one important business service.
type Outcome struct {
	ServiceID   string `json:"service_id"`
	ServiceName string `json:"service_name"`
	Status      string `json:"status"`
	// DisruptionSeconds is how long the service is down. It is absent when
	// the service stays up, or when the length cannot be worked out.
	DisruptionSeconds *float64 `json:"disruption_seconds,omitempty"`
	ToleranceSeconds  *float64 `json:"tolerance_seconds,omitempty"`
	// Path runs from the service to the failed entity that keeps it down
	// longest. It is empty when the service is unaffected.
	Path             []analysis.PathStep `json:"path"`
	CustomerSegments []string            `json:"customer_segments"`
	// Notes are the assumptions and weaknesses behind this outcome.
	Notes []string `json:"notes"`
}

// Result is the outcome of one simulation.
type Result struct {
	Failed   []analysis.PathStep `json:"failed"`
	Outcomes []Outcome           `json:"outcomes"`
	ByStatus map[string]int      `json:"by_status"`
	// EntitiesDown counts everything taken down, the failed entities included.
	EntitiesDown int `json:"entities_down"`
}

// Worst returns the most severe status among the outcomes.
func (r Result) Worst() string {
	worst := StatusUnaffected
	for _, o := range r.Outcomes {
		if statusRank[o.Status] < statusRank[worst] {
			worst = o.Status
		}
	}
	return worst
}

// state is how one entity fares in the scenario.
type state struct {
	down bool
	// seconds is how long it is down; +Inf when that is unknown.
	seconds  float64
	degraded bool
	// via is the entity it relies on that keeps it down longest, or that
	// degrades it; empty for a failed entity that is its own cause.
	via   string
	notes []string
}

type simulator struct {
	in       Input
	failed   map[string]bool
	memo     map[string]*state
	visiting map[string]bool
}

// Run simulates the failure of in.Failed.
func Run(in Input) Result {
	s := simulator{in: in, failed: map[string]bool{}, memo: map[string]*state{}, visiting: map[string]bool{}}
	result := Result{Failed: []analysis.PathStep{}, Outcomes: []Outcome{}, ByStatus: map[string]int{}}
	for _, id := range in.Failed {
		if e, ok := in.Projection.Entity(id); ok && !s.failed[id] {
			s.failed[id] = true
			result.Failed = append(result.Failed, analysis.PathStep{ID: e.ID, Name: e.Name, Kind: e.Kind})
		}
	}
	sort.Slice(result.Failed, func(i, j int) bool { return result.Failed[i].Name < result.Failed[j].Name })

	for _, svc := range in.Services {
		st := s.eval(svc.ID)
		o := Outcome{
			ServiceID: svc.ID, ServiceName: svc.Name, Status: StatusUnaffected, ToleranceSeconds: svc.MaxDurationSeconds,
			Path: []analysis.PathStep{}, CustomerSegments: []string{}, Notes: []string{},
		}
		switch {
		case st.down && math.IsInf(st.seconds, 1):
			o.Status = StatusUndetermined
		case st.down:
			seconds := st.seconds
			o.DisruptionSeconds = &seconds
			switch {
			case svc.MaxDurationSeconds == nil:
				o.Status = StatusUndetermined
				o.Notes = append(o.Notes, "The service has no approved maximum tolerable duration to compare against.")
			case seconds > *svc.MaxDurationSeconds:
				o.Status = StatusBreach
			default:
				o.Status = StatusWithinTolerance
			}
		case st.degraded:
			o.Status = StatusDegraded
		}
		if o.Status != StatusUnaffected {
			o.Path, o.Notes = s.explain(svc.ID, o.Notes)
			for _, r := range in.Projection.Traverse(svc.ID, graph.Dependents, 0) {
				if r.Entity.Kind == "customer_segment" {
					o.CustomerSegments = append(o.CustomerSegments, r.Entity.Name)
				}
			}
			sort.Strings(o.CustomerSegments)
		}
		result.Outcomes = append(result.Outcomes, o)
		result.ByStatus[o.Status]++
	}
	sort.SliceStable(result.Outcomes, func(i, j int) bool {
		a, b := result.Outcomes[i], result.Outcomes[j]
		if statusRank[a.Status] != statusRank[b.Status] {
			return statusRank[a.Status] < statusRank[b.Status]
		}
		return a.ServiceName < b.ServiceName
	})

	// Count what is down across the whole map, not only under the services.
	for _, e := range in.Projection.Entities() {
		if s.eval(e.ID).down {
			result.EntitiesDown++
		}
	}
	return result
}

// explain follows the causes from an entity down to a failed one, collecting
// the notes along the way.
func (s *simulator) explain(id string, notes []string) ([]analysis.PathStep, []string) {
	var path []analysis.PathStep
	seen := map[string]bool{}
	for id != "" && !seen[id] {
		seen[id] = true
		e, _ := s.in.Projection.Entity(id)
		path = append(path, analysis.PathStep{ID: e.ID, Name: e.Name, Kind: e.Kind})
		st := s.memo[id]
		if st == nil {
			break
		}
		for _, note := range st.notes {
			if !contains(notes, note) {
				notes = append(notes, note)
			}
		}
		id = st.via
	}
	return path, notes
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// eval works out the state of one entity, following what it relies on.
func (s *simulator) eval(id string) *state {
	if st, ok := s.memo[id]; ok {
		return st
	}
	// A dependency cycle cannot make itself fail: treat the entity being
	// worked out as up.
	if s.visiting[id] {
		return &state{}
	}
	s.visiting[id] = true
	defer delete(s.visiting, id)

	st := &state{}
	entity, _ := s.in.Projection.Entity(id)

	// worse records a cause that keeps the entity down for longer.
	worse := func(seconds float64, via string, notes ...string) {
		if !st.down || seconds > st.seconds {
			st.down, st.seconds, st.via = true, seconds, via
		}
		st.notes = append(st.notes, notes...)
	}

	if s.failed[id] {
		switch rec, ok := s.in.Recovery[id]; {
		case s.in.AssumedOutageSeconds != nil:
			worse(*s.in.AssumedOutageSeconds, "")
		case ok && rec.DemonstratedSeconds != nil:
			worse(*rec.DemonstratedSeconds, "")
		case ok:
			worse(rec.RTOSeconds, "", entity.Name+" is taken to recover within its objective, which has not been tested.")
		default:
			worse(math.Inf(1), "", entity.Name+" has no recovery time recorded, so how long it stays down is unknown.")
		}
	}

	// Relationships with a substitute, grouped by type: alternatives to each other.
	alternatives := map[string][]graph.Relationship{}
	var types []string
	for _, r := range s.in.Projection.Outgoing(id) {
		target := s.eval(r.TargetID)
		// Degradation passes up any relationship; so does an outage across a
		// soft one.
		if (target.degraded || (target.down && r.DependencyMode != "hard")) && !st.degraded {
			st.degraded = true
			if !st.down {
				st.via = r.TargetID
			}
		}
		switch {
		case r.DependencyMode != "hard":
		case r.Substitutability == "none":
			if target.down {
				worse(target.seconds, r.TargetID)
			}
		default:
			if _, seen := alternatives[r.Type]; !seen {
				types = append(types, r.Type)
			}
			alternatives[r.Type] = append(alternatives[r.Type], r)
		}
	}
	sort.Strings(types)

	for _, relType := range types {
		group := alternatives[relType]
		var down []graph.Relationship
		for _, r := range group {
			if s.eval(r.TargetID).down {
				down = append(down, r)
			}
		}
		switch {
		case len(down) == 0:
		case len(down) == len(group) && len(group) > 1:
			// The substitute went down with the primary: wait for the first back.
			first := down[0]
			for _, r := range down[1:] {
				if s.eval(r.TargetID).seconds < s.eval(first.TargetID).seconds {
					first = r
				}
			}
			worse(s.eval(first.TargetID).seconds, first.TargetID,
				entity.Name+" had nothing to fail over to: all of its alternatives failed together.")
		default:
			// Fail over to what is still up. The slowest switch sets the outage.
			for _, r := range down {
				target := s.eval(r.TargetID)
				seconds := 0.0
				if r.FailoverSeconds != nil {
					seconds = *r.FailoverSeconds
				}
				var notes []string
				if len(group) == 1 {
					name := r.TargetID
					if e, ok := s.in.Projection.Entity(r.TargetID); ok {
						name = e.Name
					}
					notes = append(notes, "The substitute for "+name+" is not in the map, so it is assumed to be unaffected.")
				}
				worse(math.Min(seconds, target.seconds), r.TargetID, notes...)
			}
		}
	}

	s.memo[id] = st
	return st
}
