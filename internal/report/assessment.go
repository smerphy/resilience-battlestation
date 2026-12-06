// Package report assembles regulatory evidence from the graph, the registry
// and the analysis engine, and renders it.
package report

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/smerphy/resilience-battlestation/internal/analysis"
	"github.com/smerphy/resilience-battlestation/internal/graph"
	"github.com/smerphy/resilience-battlestation/internal/incident"
	"github.com/smerphy/resilience-battlestation/internal/simulation"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

const durationMetric = "max_duration"

// Position is everything known about the firm's resilience at one moment.
type Position struct {
	ValidAt    time.Time
	Projection *graph.Projection
	Registry   []store.RegistryEntry
	// Input is what the analysis ran on: the designated services with their
	// tolerances, and recovery objectives.
	Input    analysis.Input
	Analysis analysis.Result
}

// LoadPosition reads the graph and registry at validAt and runs the analysis
// over the important business services designated then.
func LoadPosition(ctx context.Context, st *store.Store, tenantID uuid.UUID, validAt time.Time) (Position, error) {
	pos := Position{ValidAt: validAt}
	var err error
	// Both the graph and what was known about it are taken at validAt, so the
	// result reproduces what the firm could have seen at the time.
	if pos.Projection, err = st.LoadProjection(ctx, tenantID, validAt, validAt); err != nil {
		return pos, err
	}
	if pos.Registry, err = st.LoadRegistry(ctx, tenantID, validAt); err != nil {
		return pos, err
	}
	objectives, err := st.LoadRecoveryObjectives(ctx, tenantID, validAt)
	if err != nil {
		return pos, err
	}

	in := analysis.Input{Projection: pos.Projection, Recovery: make(map[string]analysis.Recovery, len(objectives))}
	for id, o := range objectives {
		in.Recovery[id] = analysis.Recovery{RTOSeconds: o.RTOSeconds, DemonstratedSeconds: o.DemonstratedSeconds}
	}
	for _, entry := range pos.Registry {
		if entry.Designation == nil {
			continue
		}
		svc := analysis.Service{ID: entry.ServiceID, Name: entry.ServiceName}
		for _, t := range entry.Tolerances {
			if t.Metric == durationMetric {
				threshold := t.Threshold
				svc.MaxDurationSeconds = &threshold
			}
		}
		in.Services = append(in.Services, svc)
	}
	pos.Input = in
	pos.Analysis = analysis.Run(in)
	return pos, nil
}

// Evidence is the record of testing and remediation at one moment.
type Evidence struct {
	Scenarios    []store.Scenario
	Tests        []store.ScenarioTest
	Remediations []store.Remediation
	Incidents    []store.Incident
}

// LoadEvidence reads the scenario library, the tests performed by validAt
// and the remediation actions raised by then.
func LoadEvidence(ctx context.Context, st *store.Store, tenantID uuid.UUID, validAt time.Time) (Evidence, error) {
	var ev Evidence
	var err error
	if ev.Scenarios, err = st.ListScenarios(ctx, tenantID, false); err != nil {
		return ev, err
	}
	if ev.Tests, err = st.ListScenarioTests(ctx, tenantID, "", validAt); err != nil {
		return ev, err
	}
	if ev.Remediations, err = st.ListRemediations(ctx, tenantID, validAt); err != nil {
		return ev, err
	}
	ev.Incidents, err = st.ListIncidents(ctx, tenantID, "", validAt)
	return ev, err
}

// IncidentSection reports one incident and what was learned from it.
type IncidentSection struct {
	Title         string     `json:"title"`
	Severity      string     `json:"severity"`
	Status        string     `json:"status"`
	StartedAt     time.Time  `json:"started_at"`
	ResolvedAt    *time.Time `json:"resolved_at,omitempty"`
	Reportability string     `json:"reportability"`
	// Services are the confirmed impacts, as they stood at resolution. Empty
	// while the incident is open.
	Services  []incident.Clock    `json:"services"`
	Breaches  int                 `json:"breaches"`
	RootCause string              `json:"root_cause"`
	Lessons   string              `json:"lessons"`
	Actions   []store.Remediation `json:"actions"`
}

// ScenarioSection reports the latest test of one scenario.
type ScenarioSection struct {
	Name     string   `json:"name"`
	Category string   `json:"category"`
	Failed   []string `json:"failed"`
	Tested   bool     `json:"tested"`
	// The fields below describe the latest test, when there is one.
	TestID      string     `json:"test_id,omitempty"`
	TestType    string     `json:"test_type,omitempty"`
	PerformedAt *time.Time `json:"performed_at,omitempty"`
	PerformedBy string     `json:"performed_by,omitempty"`
	Notes       string     `json:"notes,omitempty"`
	WorstStatus string     `json:"worst_status,omitempty"`
	// Outcomes lists the services the scenario disrupts or degrades.
	Outcomes   []simulation.Outcome `json:"outcomes"`
	Unaffected int                  `json:"unaffected"`
	// Actions are the remediation actions raised from the test.
	Actions []store.Remediation `json:"actions"`
}

// FindingRow is a vulnerability with the actions raised against it.
type FindingRow struct {
	analysis.Finding
	Actions []store.Remediation `json:"actions"`
}

// Assessment is the content of the self-assessment document.
type Assessment struct {
	Firm        string    `json:"firm"`
	ValidAt     time.Time `json:"valid_at"`
	GeneratedAt time.Time `json:"generated_at"`
	GeneratedBy string    `json:"generated_by"`

	Services []ServiceSection `json:"services"`
	// NotDesignated names business services with no approved designation.
	NotDesignated []string `json:"not_designated"`
	// OpenProposals counts designations and tolerances awaiting approval.
	OpenProposals int `json:"open_proposals"`

	Findings   []FindingRow   `json:"findings"`
	BySeverity map[string]int `json:"findings_by_severity"`

	Scenarios []ScenarioSection `json:"scenarios"`
	Incidents []IncidentSection `json:"incidents"`
	// ToleranceBreaches counts confirmed breaches across the incidents.
	ToleranceBreaches int `json:"tolerance_breaches"`
	// OpenActions and OverdueActions count remediation actions not yet closed.
	OpenActions    int `json:"open_actions"`
	OverdueActions int `json:"overdue_actions"`
	// WithoutAction counts vulnerabilities with no action and no accepted risk.
	WithoutAction int `json:"vulnerabilities_without_action"`
}

// ServiceSection covers one important business service.
type ServiceSection struct {
	Entry            store.RegistryEntry `json:"registry"`
	CustomerSegments []string            `json:"customer_segments"`
	Resources        []ResourceGroup     `json:"resources"`
	// Attested and Mapped count the entities supporting the service.
	Attested int                `json:"attested"`
	Mapped   int                `json:"mapped"`
	Findings []analysis.Finding `json:"findings"`
}

// ResourceGroup lists the entities of one pillar that a service relies on.
type ResourceGroup struct {
	Pillar string   `json:"pillar"`
	Label  string   `json:"label"`
	Names  []string `json:"names"`
}

// Pillars in the order the regulators list resource types, with the
// structural ones after.
var pillarOrder = []struct{ code, label string }{
	{"people", "People"},
	{"processes", "Processes"},
	{"technology", "Technology"},
	{"facilities", "Facilities"},
	{"information", "Information"},
	{"third_party", "Third parties"},
	{"business_service", "Channels and services"},
}

// BuildAssessment turns a position into the document content.
func BuildAssessment(pos Position, ev Evidence, firm, generatedBy string, generatedAt time.Time) Assessment {
	a := Assessment{
		Firm: firm, ValidAt: pos.ValidAt, GeneratedAt: generatedAt, GeneratedBy: generatedBy,
		Services: []ServiceSection{}, NotDesignated: []string{},
		Findings: []FindingRow{}, BySeverity: pos.Analysis.BySeverity, Scenarios: []ScenarioSection{}, Incidents: []IncidentSection{},
	}

	actions := map[string][]store.Remediation{}
	for _, action := range ev.Remediations {
		key := action.SubjectType + " " + action.SubjectRef
		actions[key] = append(actions[key], action)
		if action.ClosedAt == nil {
			a.OpenActions++
			if action.Overdue {
				a.OverdueActions++
			}
		}
	}
	for _, f := range pos.Analysis.Findings {
		row := FindingRow{Finding: f, Actions: actions[store.SubjectVulnerability+" "+f.ID]}
		if len(row.Actions) == 0 {
			a.WithoutAction++
		}
		a.Findings = append(a.Findings, row)
	}

	// Tests arrive newest first, so the first seen for a scenario is its latest.
	latest := map[string]store.ScenarioTest{}
	for _, test := range ev.Tests {
		if _, seen := latest[test.ScenarioID]; !seen {
			latest[test.ScenarioID] = test
		}
	}
	for _, sc := range ev.Scenarios {
		section := ScenarioSection{Name: sc.Name, Category: sc.Category, Failed: []string{}, Outcomes: []simulation.Outcome{}}
		for _, id := range sc.EntityIDs {
			if e, ok := pos.Projection.Entity(id); ok {
				section.Failed = append(section.Failed, e.Name)
			}
		}
		if test, ok := latest[sc.ID]; ok {
			performedAt := test.PerformedAt
			section.Tested, section.TestID, section.TestType = true, test.ID, test.TestType
			section.PerformedAt, section.PerformedBy = &performedAt, test.PerformedBy
			section.Notes, section.WorstStatus = test.Notes, test.WorstStatus
			section.Actions = actions[store.SubjectScenarioTest+" "+test.ID]
			var result simulation.Result
			// A record that cannot be read is reported as having no outcomes
			// rather than failing the whole document.
			if err := json.Unmarshal(test.Result, &result); err == nil {
				section.Failed = section.Failed[:0]
				for _, failed := range result.Failed {
					section.Failed = append(section.Failed, failed.Name)
				}
				for _, o := range result.Outcomes {
					if o.Status == simulation.StatusUnaffected {
						section.Unaffected++
					} else {
						section.Outcomes = append(section.Outcomes, o)
					}
				}
			}
		}
		a.Scenarios = append(a.Scenarios, section)
	}

	for _, entry := range pos.Registry {
		a.OpenProposals += len(entry.ProposedTolerances)
		if entry.ProposedDesignation != nil {
			a.OpenProposals++
		}
		if entry.Designation == nil {
			a.NotDesignated = append(a.NotDesignated, entry.ServiceName)
			continue
		}

		section := ServiceSection{Entry: entry, CustomerSegments: []string{}, Findings: []analysis.Finding{}}
		for _, r := range pos.Projection.Traverse(entry.ServiceID, graph.Dependents, 0) {
			if r.Entity.Kind == "customer_segment" {
				section.CustomerSegments = append(section.CustomerSegments, r.Entity.Name)
			}
		}
		sort.Strings(section.CustomerSegments)

		byPillar := map[string][]string{}
		supporting := pos.Projection.Traverse(entry.ServiceID, graph.Dependencies, 0)
		section.Mapped = len(supporting)
		for _, r := range supporting {
			byPillar[r.Entity.Pillar] = append(byPillar[r.Entity.Pillar], r.Entity.Name)
			if r.Entity.Attestation.Status == graph.AttestationCurrent {
				section.Attested++
			}
		}
		for _, pillar := range pillarOrder {
			names := byPillar[pillar.code]
			if len(names) == 0 {
				continue
			}
			sort.Strings(names)
			section.Resources = append(section.Resources, ResourceGroup{Pillar: pillar.code, Label: pillar.label, Names: names})
		}

		for _, f := range pos.Analysis.Findings {
			for _, impact := range f.Impacts {
				if impact.ServiceID == entry.ServiceID {
					section.Findings = append(section.Findings, f)
					break
				}
			}
		}
		a.Services = append(a.Services, section)
	}

	for _, i := range ev.Incidents {
		section := IncidentSection{
			Title: i.Title, Severity: i.Severity, Status: i.Status, StartedAt: i.StartedAt, ResolvedAt: i.ResolvedAt,
			Reportability: i.Reportability, RootCause: i.RootCause, Lessons: i.Lessons,
			Services: []incident.Clock{}, Actions: []store.Remediation{},
		}
		// An incident resolved after the date of this document is shown as it stood then: open.
		if i.ResolvedAt != nil && i.ResolvedAt.After(pos.ValidAt) {
			section.Status, section.ResolvedAt, section.RootCause, section.Lessons = store.IncidentOpen, nil, "", ""
		} else if len(i.FinalPosition) > 0 {
			var final incident.Position
			if json.Unmarshal(i.FinalPosition, &final) == nil {
				for _, c := range final.Clocks {
					if !c.Confirmed {
						continue
					}
					section.Services = append(section.Services, c)
					if c.State == incident.StateBreached {
						section.Breaches++
					}
				}
			}
		}
		for _, action := range ev.Remediations {
			if action.SubjectType == store.SubjectIncident && action.SubjectRef == i.ID {
				section.Actions = append(section.Actions, action)
			}
		}
		a.ToleranceBreaches += section.Breaches
		a.Incidents = append(a.Incidents, section)
	}
	sort.SliceStable(a.Incidents, func(x, y int) bool { return a.Incidents[x].StartedAt.After(a.Incidents[y].StartedAt) })

	return a
}
