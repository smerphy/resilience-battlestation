package report

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/analysis"
	"github.com/smerphy/resilience-battlestation/internal/graph"
	"github.com/smerphy/resilience-battlestation/internal/incident"
	"github.com/smerphy/resilience-battlestation/internal/simulation"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

// Signal levels, from worst to best. LevelNone means there is nothing to say.
const (
	LevelCritical = "critical"
	LevelWarning  = "warning"
	LevelGood     = "good"
	LevelNone     = "none"
)

var levelRank = map[string]int{LevelCritical: 0, LevelWarning: 1, LevelGood: 2, LevelNone: 3}

// Signal is one cell of the posture board: a level with words to go with it.
type Signal struct {
	Level  string `json:"level"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
}

// Posture is the firm's standing, service by service, at one moment.
type Posture struct {
	ValidAt  time.Time        `json:"valid_at"`
	Services []ServicePosture `json:"services"`
	// NotDesignated are business services with no approved designation.
	NotDesignated []ServiceRef `json:"not_designated"`
	// Shared are the entities that most important business services rely on.
	Shared []SharedDependency `json:"shared_dependencies"`
}

// ServiceRef names a business service.
type ServiceRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ServicePosture is everything held about one important business service.
type ServicePosture struct {
	Entry            store.RegistryEntry `json:"registry"`
	ToleranceSeconds *float64            `json:"tolerance_seconds,omitempty"`
	CustomerSegments []string            `json:"customer_segments"`

	// Overall is the worst of the signals.
	Overall string        `json:"overall"`
	Signals SignalColumns `json:"signals"`

	// Chain is what the service relies on, grouped into stages.
	Chain    []ChainStage `json:"chain"`
	Mapped   int          `json:"mapped"`
	Attested int          `json:"attested"`

	Findings  []FindingRow        `json:"findings"`
	Tests     []ServiceTest       `json:"tests"`
	Actions   []store.Remediation `json:"actions"`
	Incidents []ServiceIncident   `json:"incidents"`
}

// SignalColumns are the columns of the posture board.
type SignalColumns struct {
	Tolerance       Signal `json:"tolerance"`
	Testing         Signal `json:"testing"`
	Mapping         Signal `json:"mapping"`
	Vulnerabilities Signal `json:"vulnerabilities"`
	Remediation     Signal `json:"remediation"`
	Incidents       Signal `json:"incidents"`
}

// ChainStage groups the entities of one kind of resource.
type ChainStage struct {
	Code  string      `json:"code"`
	Label string      `json:"label"`
	Items []ChainItem `json:"items"`
}

// ChainItem is one entity a service relies on.
type ChainItem struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Depth       int    `json:"depth"`
	HardPath    bool   `json:"hard_path"`
	Attestation string `json:"attestation"`
	// Level is the worst finding about the entity, or none.
	Level string `json:"level"`
	// Notes are the titles of the findings about the entity.
	Notes []string `json:"notes"`
	// Failing is true when an open incident names the entity as failing.
	Failing bool `json:"failing"`
}

// ServiceTest is the latest test of one scenario, as it bears on a service.
type ServiceTest struct {
	TestID            string    `json:"test_id"`
	ScenarioID        string    `json:"scenario_id"`
	ScenarioName      string    `json:"scenario_name"`
	TestType          string    `json:"test_type"`
	PerformedAt       time.Time `json:"performed_at"`
	Status            string    `json:"status"`
	DisruptionSeconds *float64  `json:"disruption_seconds,omitempty"`
	ToleranceSeconds  *float64  `json:"tolerance_seconds,omitempty"`
}

// OpenIncident is an incident that was open at the moment of the posture.
type OpenIncident struct {
	Incident store.Incident
	// Position is nil when the tolerance position at that moment is not known.
	Position *incident.Position
	// FailingIDs are the entities the incident names as failing.
	FailingIDs []string
}

// ServiceIncident is an open incident as it bears on one service.
type ServiceIncident struct {
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	Severity string          `json:"severity"`
	Clock    *incident.Clock `json:"clock,omitempty"`
}

// SharedDependency is an entity several important business services rely on.
type SharedDependency struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Level    string   `json:"level"`
	Notes    []string `json:"notes"`
	Services []string `json:"services"`
}

// maxShared bounds the shared dependency list to the most relied upon.
const maxShared = 8

// Chain stages in the order a customer's request travels: channels first,
// then the work, the systems, and what those stand on.
var chainOrder = []struct{ pillar, label string }{
	{"business_service", "Channels and services"},
	{"processes", "Processes"},
	{"technology", "Technology"},
	{"information", "Information"},
	{"facilities", "Facilities"},
	{"people", "People"},
	{"third_party", "Third parties"},
}

func severityLevel(severity string) string {
	switch severity {
	case analysis.SeverityCritical, analysis.SeverityHigh:
		return LevelCritical
	case analysis.SeverityMedium, analysis.SeverityLow:
		return LevelWarning
	}
	return LevelNone
}

func worse(a, b string) string {
	if levelRank[b] < levelRank[a] {
		return b
	}
	return a
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// BuildPosture assembles the posture board from a position and its evidence.
func BuildPosture(pos Position, ev Evidence, open []OpenIncident) Posture {
	p := Posture{ValidAt: pos.ValidAt, Services: []ServicePosture{}, NotDesignated: []ServiceRef{}, Shared: []SharedDependency{}}

	actionsBySubject := map[string][]store.Remediation{}
	for _, action := range ev.Remediations {
		key := action.SubjectType + " " + action.SubjectRef
		actionsBySubject[key] = append(actionsBySubject[key], action)
	}

	// Findings about a single entity colour that entity wherever it appears.
	entityLevel := map[string]string{}
	entityNotes := map[string][]string{}
	for _, f := range pos.Analysis.Findings {
		if f.EntityID == "" {
			continue
		}
		level, seen := entityLevel[f.EntityID]
		if !seen {
			level = LevelNone
		}
		entityLevel[f.EntityID] = worse(level, severityLevel(f.Severity))
		entityNotes[f.EntityID] = append(entityNotes[f.EntityID], f.Title)
	}

	failing := map[string]bool{}
	for _, o := range open {
		for _, id := range o.FailingIDs {
			failing[id] = true
		}
	}

	latestTests := latestOutcomes(ev)
	reliedOnBy := map[string][]string{}

	for _, entry := range pos.Registry {
		if entry.Designation == nil {
			p.NotDesignated = append(p.NotDesignated, ServiceRef{ID: entry.ServiceID, Name: entry.ServiceName})
			continue
		}
		sp := ServicePosture{
			Entry: entry, CustomerSegments: []string{}, Chain: []ChainStage{},
			Findings: []FindingRow{}, Tests: []ServiceTest{}, Actions: []store.Remediation{}, Incidents: []ServiceIncident{},
		}
		for _, t := range entry.Tolerances {
			if t.Metric == durationMetric {
				threshold := t.Threshold
				sp.ToleranceSeconds = &threshold
			}
		}
		for _, r := range pos.Projection.Traverse(entry.ServiceID, graph.Dependents, 0) {
			if r.Entity.Kind == "customer_segment" {
				sp.CustomerSegments = append(sp.CustomerSegments, r.Entity.Name)
			}
		}
		sort.Strings(sp.CustomerSegments)

		byPillar := map[string][]ChainItem{}
		supporting := pos.Projection.Traverse(entry.ServiceID, graph.Dependencies, 0)
		sp.Mapped = len(supporting)
		for _, r := range supporting {
			level, ok := entityLevel[r.Entity.ID]
			if !ok {
				level = LevelNone
			}
			notes := entityNotes[r.Entity.ID]
			if notes == nil {
				notes = []string{}
			}
			byPillar[r.Entity.Pillar] = append(byPillar[r.Entity.Pillar], ChainItem{
				ID: r.Entity.ID, Name: r.Entity.Name, Kind: r.Entity.Kind, Depth: r.Depth, HardPath: r.HardPath,
				Attestation: r.Entity.Attestation.Status, Level: level, Notes: notes, Failing: failing[r.Entity.ID],
			})
			if r.Entity.Attestation.Status == graph.AttestationCurrent {
				sp.Attested++
			}
			reliedOnBy[r.Entity.ID] = append(reliedOnBy[r.Entity.ID], entry.ServiceName)
		}
		for _, stage := range chainOrder {
			items := byPillar[stage.pillar]
			if len(items) == 0 {
				continue
			}
			sp.Chain = append(sp.Chain, ChainStage{Code: stage.pillar, Label: stage.label, Items: items})
		}

		findingIDs := map[string]bool{}
		for _, f := range pos.Analysis.Findings {
			for _, impact := range f.Impacts {
				if impact.ServiceID == entry.ServiceID {
					actions := actionsBySubject[store.SubjectVulnerability+" "+f.ID]
					if actions == nil {
						actions = []store.Remediation{}
					}
					sp.Findings = append(sp.Findings, FindingRow{Finding: f, Actions: actions})
					findingIDs[f.ID] = true
					break
				}
			}
		}
		for _, action := range ev.Remediations {
			if action.ClosedAt != nil {
				continue
			}
			forService := action.ServiceID != nil && *action.ServiceID == entry.ServiceID
			if forService || (action.SubjectType == store.SubjectVulnerability && findingIDs[action.SubjectRef]) {
				sp.Actions = append(sp.Actions, action)
			}
		}
		for _, lt := range latestTests {
			for _, o := range lt.outcomes {
				if o.ServiceID != entry.ServiceID {
					continue
				}
				sp.Tests = append(sp.Tests, ServiceTest{
					TestID: lt.test.ID, ScenarioID: lt.test.ScenarioID, ScenarioName: lt.test.ScenarioName,
					TestType: lt.test.TestType, PerformedAt: lt.test.PerformedAt,
					Status: o.Status, DisruptionSeconds: o.DisruptionSeconds, ToleranceSeconds: o.ToleranceSeconds,
				})
			}
		}
		for _, o := range open {
			si := ServiceIncident{ID: o.Incident.ID, Title: o.Incident.Title, Severity: o.Incident.Severity}
			if o.Position == nil {
				continue
			}
			for i := range o.Position.Clocks {
				if o.Position.Clocks[i].ServiceID == entry.ServiceID {
					clock := o.Position.Clocks[i]
					si.Clock = &clock
				}
			}
			if si.Clock != nil {
				sp.Incidents = append(sp.Incidents, si)
			}
		}

		sp.Signals = signalsFor(sp)
		sp.Overall = LevelNone
		for _, s := range []Signal{sp.Signals.Tolerance, sp.Signals.Testing, sp.Signals.Mapping, sp.Signals.Vulnerabilities, sp.Signals.Remediation, sp.Signals.Incidents} {
			sp.Overall = worse(sp.Overall, s.Level)
		}
		p.Services = append(p.Services, sp)
	}

	for id, services := range reliedOnBy {
		if len(services) < 2 {
			continue
		}
		e, ok := pos.Projection.Entity(id)
		if !ok {
			continue
		}
		level, ok := entityLevel[id]
		if !ok {
			level = LevelNone
		}
		notes := entityNotes[id]
		if notes == nil {
			notes = []string{}
		}
		sort.Strings(services)
		p.Shared = append(p.Shared, SharedDependency{ID: id, Name: e.Name, Kind: e.Kind, Level: level, Notes: notes, Services: services})
	}
	sort.Slice(p.Shared, func(i, j int) bool {
		a, b := p.Shared[i], p.Shared[j]
		if len(a.Services) != len(b.Services) {
			return len(a.Services) > len(b.Services)
		}
		if levelRank[a.Level] != levelRank[b.Level] {
			return levelRank[a.Level] < levelRank[b.Level]
		}
		return a.Name < b.Name
	})
	if len(p.Shared) > maxShared {
		p.Shared = p.Shared[:maxShared]
	}
	return p
}

type latestTest struct {
	test     store.ScenarioTest
	outcomes []simulation.Outcome
}

// latestOutcomes returns the latest test of each scenario still in the
// library, with the outcomes for the services it disrupted or degraded.
func latestOutcomes(ev Evidence) []latestTest {
	current := map[string]bool{}
	for _, sc := range ev.Scenarios {
		current[sc.ID] = true
	}
	seen := map[string]bool{}
	out := []latestTest{}
	// Tests arrive newest first, so the first seen for a scenario is its latest.
	for _, test := range ev.Tests {
		if seen[test.ScenarioID] || !current[test.ScenarioID] {
			continue
		}
		seen[test.ScenarioID] = true
		var result simulation.Result
		if err := json.Unmarshal(test.Result, &result); err != nil {
			continue
		}
		lt := latestTest{test: test}
		for _, o := range result.Outcomes {
			if o.Status != simulation.StatusUnaffected {
				lt.outcomes = append(lt.outcomes, o)
			}
		}
		out = append(out, lt)
	}
	return out
}

func signalsFor(sp ServicePosture) SignalColumns {
	var c SignalColumns

	switch {
	case sp.ToleranceSeconds != nil:
		c.Tolerance = Signal{LevelGood, describeSeconds(*sp.ToleranceSeconds), "Approved"}
	case hasDurationTolerance(sp.Entry.ProposedTolerances):
		c.Tolerance = Signal{LevelWarning, "Proposed", "Awaiting approval"}
	default:
		c.Tolerance = Signal{LevelCritical, "Not set", "No maximum tolerable duration"}
	}

	c.Testing = Signal{LevelWarning, "Not tested", "No scenario test disrupts this service"}
	testRank := map[string]int{simulation.StatusBreach: 0, simulation.StatusUndetermined: 1, simulation.StatusWithinTolerance: 2, simulation.StatusDegraded: 3}
	var worstTest *ServiceTest
	for i := range sp.Tests {
		if worstTest == nil || testRank[sp.Tests[i].Status] < testRank[worstTest.Status] {
			worstTest = &sp.Tests[i]
		}
	}
	if worstTest != nil {
		switch worstTest.Status {
		case simulation.StatusBreach:
			label := "Tolerance exceeded"
			if worstTest.DisruptionSeconds != nil && worstTest.ToleranceSeconds != nil {
				label = fmt.Sprintf("%s against %s", describeSeconds(*worstTest.DisruptionSeconds), describeSeconds(*worstTest.ToleranceSeconds))
			}
			c.Testing = Signal{LevelCritical, label, worstTest.ScenarioName}
		case simulation.StatusUndetermined:
			c.Testing = Signal{LevelWarning, "Could not be determined", worstTest.ScenarioName}
		default:
			c.Testing = Signal{LevelGood, "Within tolerance", plural(len(sp.Tests), "scenario", "scenarios")}
		}
	}

	switch {
	case sp.Mapped == 0:
		c.Mapping = Signal{LevelCritical, "Not mapped", "Nothing is recorded as supporting this service"}
	case sp.Attested < sp.Mapped:
		c.Mapping = Signal{LevelWarning, fmt.Sprintf("%d of %d attested", sp.Attested, sp.Mapped), plural(sp.Mapped-sp.Attested, "item needs", "items need") + " attestation"}
	default:
		c.Mapping = Signal{LevelGood, "Attested", plural(sp.Mapped, "item", "items")}
	}

	c.Vulnerabilities = Signal{Level: LevelNone, Label: "None open"}
	withoutAction := 0
	if len(sp.Findings) > 0 {
		level, worst := LevelNone, sp.Findings[0]
		for _, f := range sp.Findings {
			if l := severityLevel(f.Severity); levelRank[l] < levelRank[level] {
				level, worst = l, f
			}
			if len(f.Actions) == 0 {
				withoutAction++
			}
		}
		c.Vulnerabilities = Signal{level, plural(len(sp.Findings), "open", "open"), worst.Title}
	}

	overdue := 0
	for _, a := range sp.Actions {
		if a.Overdue {
			overdue++
		}
	}
	switch {
	case overdue > 0:
		c.Remediation = Signal{LevelCritical, plural(overdue, "overdue", "overdue"), plural(len(sp.Actions), "action open", "actions open")}
	case withoutAction > 0:
		c.Remediation = Signal{LevelWarning, plural(withoutAction, "without action", "without action"), "Vulnerabilities with no action and no accepted risk"}
	case len(sp.Actions) > 0:
		c.Remediation = Signal{LevelGood, plural(len(sp.Actions), "in progress", "in progress"), ""}
	default:
		c.Remediation = Signal{Level: LevelNone, Label: "None planned"}
	}

	c.Incidents = Signal{Level: LevelNone, Label: "None open"}
	for _, i := range sp.Incidents {
		s := Signal{LevelWarning, "Impact predicted", i.Title}
		if i.Clock.Confirmed {
			switch i.Clock.State {
			case incident.StateBreached:
				s = Signal{LevelCritical, "Tolerance breached", i.Title}
			case incident.StateApproaching:
				s = Signal{LevelCritical, "Approaching tolerance", i.Title}
			case incident.StateDegraded:
				s = Signal{LevelWarning, "Degraded", i.Title}
			default:
				s = Signal{LevelWarning, "Disrupted", i.Title}
			}
		}
		if levelRank[s.Level] < levelRank[c.Incidents.Level] {
			c.Incidents = s
		}
	}
	return c
}

func hasDurationTolerance(tolerances []store.Tolerance) bool {
	for _, t := range tolerances {
		if t.Metric == durationMetric {
			return true
		}
	}
	return false
}

// describeSeconds renders a duration compactly: "4h", "1h 30m", "2d".
func describeSeconds(seconds float64) string {
	total := int64(seconds + 0.5)
	days, hours, minutes := total/86400, total%86400/3600, total%3600/60
	switch {
	case days > 0 && hours > 0:
		return fmt.Sprintf("%dd %dh", days, hours)
	case days > 0:
		return fmt.Sprintf("%dd", days)
	case hours > 0 && minutes > 0:
		return fmt.Sprintf("%dh %dm", hours, minutes)
	case hours > 0:
		return fmt.Sprintf("%dh", hours)
	case minutes > 0:
		return fmt.Sprintf("%dm", minutes)
	}
	return fmt.Sprintf("%ds", total)
}
