// Package analysis finds resilience weaknesses in a point-in-time projection
// of the graph. It is pure: the same inputs always give the same findings.
//
// Failure model. A relationship reads "source relies on target".
//   - hard, no substitute: the source is down for as long as the target is.
//     A chain of these from a service is a strict path, and every entity on
//     one is something whose failure alone takes the service down.
//   - hard, with a substitute: the source is down for the failover time, then
//     recovers. Entities beyond such a relationship are not strict.
//   - soft: the source degrades but keeps working.
package analysis

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/graph"
)

// Finding types.
const (
	TypeSinglePointOfFailure = "single_point_of_failure"
	TypeKeyPerson            = "key_person_dependency"
	TypeRecoveryExceeds      = "recovery_exceeds_tolerance"
	TypeFailoverExceeds      = "failover_exceeds_tolerance"
	TypeRecoveryNotEvidenced = "recovery_not_demonstrated"
	TypeNoRecoveryObjective  = "no_recovery_objective"
	TypeConcentration        = "concentration"
	TypeUnattestedMap        = "unattested_map"
)

// Severities, most severe first.
const (
	SeverityCritical = "critical"
	SeverityHigh     = "high"
	SeverityMedium   = "medium"
	SeverityLow      = "low"
)

var severityRank = map[string]int{SeverityCritical: 0, SeverityHigh: 1, SeverityMedium: 2, SeverityLow: 3}

// Service is an important business service to analyse.
type Service struct {
	ID   string
	Name string
	// MaxDurationSeconds is the approved maximum tolerable duration, if set.
	MaxDurationSeconds *float64
}

// Recovery holds the recovery objectives of one entity.
type Recovery struct {
	RTOSeconds float64
	// DemonstratedSeconds is the recovery time achieved in the latest test.
	DemonstratedSeconds *float64
}

// Input is everything an analysis run reads.
type Input struct {
	Projection *graph.Projection
	Services   []Service
	Recovery   map[string]Recovery
}

// PathStep is one entity on the path from a service to a finding's subject.
type PathStep struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Impact says how a finding affects one important business service.
type Impact struct {
	ServiceID   string `json:"service_id"`
	ServiceName string `json:"service_name"`
	// Path runs from the service to the subject of the finding.
	Path []PathStep `json:"path"`
	// ToleranceSeconds is the service's maximum tolerable duration, when the
	// finding compares against it.
	ToleranceSeconds *float64 `json:"tolerance_seconds,omitempty"`
}

// Finding is one weakness.
type Finding struct {
	// ID is stable across runs while the weakness persists.
	ID       string `json:"id"`
	Type     string `json:"type"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	// EntityID is the subject, when the finding is about one entity.
	EntityID   string   `json:"entity_id,omitempty"`
	EntityName string   `json:"entity_name,omitempty"`
	EntityKind string   `json:"entity_kind,omitempty"`
	Impacts    []Impact `json:"impacts"`
	// CustomerSegments are the customers who use the affected services.
	CustomerSegments []string `json:"customer_segments"`
}

// Result is the outcome of one run.
type Result struct {
	Findings   []Finding      `json:"findings"`
	BySeverity map[string]int `json:"by_severity"`
	ByType     map[string]int `json:"by_type"`
	// ServicesAnalysed is the number of important business services covered.
	ServicesAnalysed int `json:"services_analysed"`
}

// Pillars whose entities are resources that can be single points of failure.
// Services, processes and customers are how resources are organised, not
// resources themselves; people are reported as key-person dependencies.
var resourcePillars = map[string]bool{
	"technology": true, "facilities": true, "third_party": true, "information": true,
}

// Kinds expected to carry a recovery objective when on a strict path.
var recoverableKinds = map[string]bool{"application": true, "datastore": true, "third_party": true}

// Kinds assessed for concentration across services.
var concentrationKinds = map[string]bool{"third_party": true, "facility": true}

// A team at or below this headcount is treated as a key-person dependency.
const smallTeamHeadcount = 2

func strict(r graph.Relationship) bool {
	return r.DependencyMode == "hard" && r.Substitutability == "none"
}

func anyPropagating(graph.Relationship) bool { return true }

// Run analyses every service in the input.
func Run(in Input) Result {
	p := in.Projection
	b := builder{p: p, findings: map[string]*Finding{}}

	concentration := map[string][]Impact{}
	viaThirdParty := map[string]map[string]bool{}

	for _, svc := range in.Services {
		if _, ok := p.Entity(svc.ID); !ok {
			continue
		}
		b.services++
		strictHops := p.Walk(svc.ID, graph.Dependencies, strict)

		impact := func(target string) Impact {
			return Impact{ServiceID: svc.ID, ServiceName: svc.Name, Path: steps(p.PathTo(strictHops, svc.ID, target))}
		}
		withTolerance := func(i Impact) Impact {
			i.ToleranceSeconds = svc.MaxDurationSeconds
			return i
		}

		// Strict path: single points of failure, key people, recovery times.
		for id := range strictHops {
			e, _ := p.Entity(id)
			switch {
			case resourcePillars[e.Pillar]:
				f := b.finding(TypeSinglePointOfFailure, e)
				f.Impacts = append(f.Impacts, impact(id))
			case isKeyPerson(e):
				f := b.finding(TypeKeyPerson, e)
				f.Impacts = append(f.Impacts, impact(id))
			}

			rec, hasRecovery := in.Recovery[id]
			switch {
			case !hasRecovery:
				if recoverableKinds[e.Kind] {
					f := b.finding(TypeNoRecoveryObjective, e)
					f.Impacts = append(f.Impacts, impact(id))
				}
			default:
				effective, demonstrated := rec.RTOSeconds, false
				if rec.DemonstratedSeconds != nil {
					effective, demonstrated = *rec.DemonstratedSeconds, true
				}
				if svc.MaxDurationSeconds != nil && effective > *svc.MaxDurationSeconds {
					f := b.finding(TypeRecoveryExceeds, e)
					f.Impacts = append(f.Impacts, withTolerance(impact(id)))
					f.Severity = moreSevere(f.Severity, SeverityHigh)
					if demonstrated {
						// A measured breach outranks a target that would breach.
						f.Severity = SeverityCritical
					}
					f.Detail = recoveryDetail(e, rec)
				} else if demonstrated && *rec.DemonstratedSeconds > rec.RTOSeconds {
					f := b.finding(TypeRecoveryNotEvidenced, e)
					f.Impacts = append(f.Impacts, impact(id))
					f.Detail = recoveryDetail(e, rec)
				}
			}
		}

		// Substituted hard dependencies of the service and its strict path:
		// the outage lasts as long as the failover.
		if svc.MaxDurationSeconds != nil {
			sources := []string{svc.ID}
			for id := range strictHops {
				sources = append(sources, id)
			}
			for _, sourceID := range sources {
				for _, r := range p.Outgoing(sourceID) {
					if r.DependencyMode != "hard" || r.Substitutability == "none" ||
						r.FailoverSeconds == nil || *r.FailoverSeconds <= *svc.MaxDurationSeconds {
						continue
					}
					target, _ := p.Entity(r.TargetID)
					source, _ := p.Entity(r.SourceID)
					f := b.findingWithID(TypeFailoverExceeds, r.ID, target)
					i := withTolerance(impact(sourceID))
					i.Path = append(i.Path, step(target))
					f.Impacts = append(f.Impacts, i)
					f.Title = fmt.Sprintf("%s takes too long to fail over from %s", source.Name, target.Name)
					f.Detail = fmt.Sprintf("If %s fails, %s switches to its %s substitute in %s.",
						target.Name, source.Name, r.Substitutability, duration(*r.FailoverSeconds))
				}
			}
		}

		// Any path: concentration and evidence quality.
		allHops := p.Walk(svc.ID, graph.Dependencies, anyPropagating)
		unattested, total := 0, len(allHops)+1
		if root, _ := p.Entity(svc.ID); root.Attestation.Status != graph.AttestationCurrent {
			unattested++
		}
		for id, hop := range allHops {
			e, _ := p.Entity(id)
			if e.Attestation.Status != graph.AttestationCurrent {
				unattested++
			}
			if !concentrationKinds[e.Kind] {
				continue
			}
			concentration[id] = append(concentration[id], Impact{
				ServiceID: svc.ID, ServiceName: svc.Name, Path: steps(p.PathTo(allHops, svc.ID, id)),
			})
			if from, _ := p.Entity(hop.From); from.Kind == "third_party" && e.Kind == "third_party" {
				if viaThirdParty[id] == nil {
					viaThirdParty[id] = map[string]bool{}
				}
				viaThirdParty[id][from.Name] = true
			}
		}
		if unattested > 0 {
			root, _ := p.Entity(svc.ID)
			f := b.findingWithID(TypeUnattestedMap, svc.ID, root)
			f.Impacts = append(f.Impacts, Impact{ServiceID: svc.ID, ServiceName: svc.Name, Path: []PathStep{step(root)}})
			f.Severity = SeverityLow
			if unattested*2 > total {
				f.Severity = SeverityMedium
			}
			f.Title = fmt.Sprintf("Map of %s is not fully attested", svc.Name)
			f.Detail = fmt.Sprintf("%d of the %d entities supporting this service have no current attestation.", unattested, total)
		}
	}

	// Concentration: one supplier or site behind several services.
	for id, impacts := range concentration {
		if len(impacts) < 2 {
			continue
		}
		e, _ := p.Entity(id)
		f := b.finding(TypeConcentration, e)
		f.Impacts = impacts
		f.Severity = SeverityMedium
		designated, _ := e.Attributes["designated_ctp"].(bool)
		if designated || len(impacts)*4 >= b.services*3 {
			f.Severity = SeverityHigh
		}
		f.Detail = fmt.Sprintf("%d of %d important business services rely on it.", len(impacts), b.services)
		if designated {
			f.Detail += " It is a designated critical third party."
		}
		if via := sortedKeys(viaThirdParty[id]); len(via) > 0 {
			f.Detail += " It is also a fourth party, reached through " + strings.Join(via, ", ") + "."
		}
	}

	return b.result()
}

type builder struct {
	p        *graph.Projection
	findings map[string]*Finding
	services int
}

func (b *builder) finding(typ string, e graph.Entity) *Finding {
	return b.findingWithID(typ, e.ID, e)
}

// findingWithID returns the finding for the type and subject, creating it
// with that type's default title and severity.
func (b *builder) findingWithID(typ, subjectID string, e graph.Entity) *Finding {
	id := typ + ":" + subjectID
	if f, ok := b.findings[id]; ok {
		return f
	}
	f := &Finding{ID: id, Type: typ, EntityID: e.ID, EntityName: e.Name, EntityKind: e.Kind}
	switch typ {
	case TypeSinglePointOfFailure:
		f.Severity = SeverityMedium
		f.Title = e.Name + " is a single point of failure"
		f.Detail = "Its failure alone stops the service, and no substitute is recorded on the path to it."
	case TypeKeyPerson:
		f.Severity = SeverityHigh
		f.Title = "Service depends on " + e.Name
		f.Detail = "The service cannot run without this person or small team, and no substitute is recorded."
	case TypeRecoveryExceeds:
		f.Severity = SeverityHigh
		f.Title = e.Name + " recovers more slowly than the impact tolerance"
	case TypeFailoverExceeds:
		f.Severity = SeverityHigh
		f.Title = "Failover from " + e.Name + " takes longer than the impact tolerance"
	case TypeRecoveryNotEvidenced:
		f.Severity = SeverityMedium
		f.Title = e.Name + " missed its recovery objective in testing"
	case TypeNoRecoveryObjective:
		f.Severity = SeverityLow
		f.Title = e.Name + " has no recovery objective"
		f.Detail = "The service stops when it fails, but no recovery time has been set or tested."
	case TypeConcentration:
		f.Title = "Several services rely on " + e.Name
	}
	b.findings[id] = f
	return f
}

func (b *builder) result() Result {
	res := Result{
		Findings:         make([]Finding, 0, len(b.findings)),
		BySeverity:       map[string]int{SeverityCritical: 0, SeverityHigh: 0, SeverityMedium: 0, SeverityLow: 0},
		ByType:           map[string]int{},
		ServicesAnalysed: b.services,
	}
	for id, f := range b.findings {
		// A missed objective is already covered when the same entity also
		// breaches a tolerance.
		if f.Type == TypeRecoveryNotEvidenced {
			if _, breach := b.findings[TypeRecoveryExceeds+":"+f.EntityID]; breach {
				delete(b.findings, id)
				continue
			}
		}
		sort.Slice(f.Impacts, func(i, j int) bool { return f.Impacts[i].ServiceName < f.Impacts[j].ServiceName })
		if f.Type == TypeSinglePointOfFailure && len(f.Impacts) > 1 {
			f.Severity = moreSevere(f.Severity, SeverityHigh)
		}

		segments := map[string]bool{}
		for _, impact := range f.Impacts {
			for _, reached := range b.p.Traverse(impact.ServiceID, graph.Dependents, 0) {
				if reached.Entity.Kind == "customer_segment" {
					segments[reached.Entity.Name] = true
				}
			}
		}
		f.CustomerSegments = sortedKeys(segments)

		res.Findings = append(res.Findings, *f)
		res.BySeverity[f.Severity]++
		res.ByType[f.Type]++
	}
	sort.Slice(res.Findings, func(i, j int) bool {
		a, c := res.Findings[i], res.Findings[j]
		if a.Severity != c.Severity {
			return severityRank[a.Severity] < severityRank[c.Severity]
		}
		if len(a.Impacts) != len(c.Impacts) {
			return len(a.Impacts) > len(c.Impacts)
		}
		if a.Type != c.Type {
			return a.Type < c.Type
		}
		return a.ID < c.ID
	})
	return res
}

func isKeyPerson(e graph.Entity) bool {
	if e.Kind == "person" {
		return true
	}
	if e.Kind != "team" {
		return false
	}
	headcount, ok := e.Attributes["headcount"].(float64)
	return ok && headcount <= smallTeamHeadcount
}

func recoveryDetail(e graph.Entity, rec Recovery) string {
	if rec.DemonstratedSeconds == nil {
		return fmt.Sprintf("%s has a recovery time objective of %s, which has not been demonstrated in a test.",
			e.Name, duration(rec.RTOSeconds))
	}
	return fmt.Sprintf("%s took %s to recover in its latest test, against an objective of %s.",
		e.Name, duration(*rec.DemonstratedSeconds), duration(rec.RTOSeconds))
}

func moreSevere(a, b string) string {
	if a == "" || severityRank[b] < severityRank[a] {
		return b
	}
	return a
}

func step(e graph.Entity) PathStep { return PathStep{ID: e.ID, Name: e.Name, Kind: e.Kind} }

func steps(path []graph.Entity) []PathStep {
	out := make([]PathStep, len(path))
	for i, e := range path {
		out[i] = step(e)
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// duration formats seconds for people: "7 h 30 min", "2 days".
func duration(seconds float64) string {
	d := time.Duration(math.Round(seconds)) * time.Second
	days := int(d / (24 * time.Hour))
	hours := int(d % (24 * time.Hour) / time.Hour)
	minutes := int(d % time.Hour / time.Minute)
	var parts []string
	if days > 0 {
		unit := "days"
		if days == 1 {
			unit = "day"
		}
		parts = append(parts, fmt.Sprintf("%d %s", days, unit))
	}
	if hours > 0 {
		parts = append(parts, fmt.Sprintf("%d h", hours))
	}
	if minutes > 0 {
		parts = append(parts, fmt.Sprintf("%d min", minutes))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("%d s", int(d/time.Second))
	}
	return strings.Join(parts, " ")
}

// FormatDuration exposes the duration format to report templates.
func FormatDuration(seconds float64) string { return duration(seconds) }
