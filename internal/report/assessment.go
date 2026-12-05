// Package report assembles regulatory evidence from the graph, the registry
// and the analysis engine, and renders it.
package report

import (
	"context"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/smerphy/resilience-battlestation/internal/analysis"
	"github.com/smerphy/resilience-battlestation/internal/graph"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

const durationMetric = "max_duration"

// Position is everything known about the firm's resilience at one moment.
type Position struct {
	ValidAt    time.Time
	Projection *graph.Projection
	Registry   []store.RegistryEntry
	Analysis   analysis.Result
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
	pos.Analysis = analysis.Run(in)
	return pos, nil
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

	Findings   []analysis.Finding `json:"findings"`
	BySeverity map[string]int     `json:"findings_by_severity"`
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
func BuildAssessment(pos Position, firm, generatedBy string, generatedAt time.Time) Assessment {
	a := Assessment{
		Firm: firm, ValidAt: pos.ValidAt, GeneratedAt: generatedAt, GeneratedBy: generatedBy,
		Services: []ServiceSection{}, NotDesignated: []string{},
		Findings: pos.Analysis.Findings, BySeverity: pos.Analysis.BySeverity,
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
	return a
}
