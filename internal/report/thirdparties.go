package report

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/analysis"
	"github.com/smerphy/resilience-battlestation/internal/graph"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

const (
	thirdPartyKind = "third_party"
	dataAssetKind  = "data_asset"

	// expiryWarningDays is how far ahead an ending contract is raised.
	expiryWarningDays = 90
	// assessmentMaxAgeDays is how old a materiality assessment may be before
	// it is raised. It is the firm's own rule, not a regulatory limit.
	assessmentMaxAgeDays = 365
)

// Gap types in the third-party register.
const (
	GapUnregistered      = "unregistered_provider"
	GapNoExitPlan        = "no_exit_plan"
	GapExitPlanUntested  = "exit_plan_untested"
	GapNotSubstitutable  = "not_substitutable"
	GapExpired           = "contract_expired"
	GapExpiring          = "contract_expiring"
	GapReviewOverdue     = "review_overdue"
	GapAssessmentStale   = "assessment_stale"
	GapNotMaterial       = "supports_service_not_material"
	GapNotAssessed       = "not_assessed"
	GapProviderIdentity  = "provider_identity_missing"
	GapUnmappedProvider  = "provider_not_in_use"
	GapUnmappedFourthPty = "fourth_party_unregistered"
)

// ServiceLink is an important business service that relies on something.
type ServiceLink struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// HardPath says the service has no alternative on the way to it.
	HardPath bool `json:"hard_path"`
	Depth    int  `json:"depth"`
}

// EntityRef names an entity in the map.
type EntityRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// ChainLink is a provider further along the supply chain. Rank 1 is the
// provider the firm contracts with; rank 2 is its supplier, and so on.
type ChainLink struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Rank int    `json:"rank"`
	// Via is the provider one rank closer to the firm.
	Via   string `json:"via"`
	ViaID string `json:"via_id"`
}

// RegisterGap is something the register is missing or a weakness it shows.
type RegisterGap struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	Severity     string `json:"severity"`
	Title        string `json:"title"`
	Detail       string `json:"detail"`
	ProviderID   string `json:"provider_id"`
	ProviderName string `json:"provider_name"`
	// ArrangementID and Reference are set when the gap is about one contract.
	ArrangementID string `json:"arrangement_id,omitempty"`
	Reference     string `json:"reference,omitempty"`
}

// ProviderRow is one third-party provider with what relies on it and the
// arrangements the firm holds with it.
type ProviderRow struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Service       string `json:"service"`
	LEI           string `json:"lei"`
	Country       string `json:"country"`
	Parent        string `json:"parent"`
	DesignatedCTP bool   `json:"designated_ctp"`
	Attestation   string `json:"attestation"`
	// Direct says something in the firm's own estate is supplied by the
	// provider. A provider that is only reached through another is a fourth
	// party.
	Direct bool `json:"direct"`
	// Supplies are the firm's own resources the provider supplies directly.
	Supplies []EntityRef `json:"supplies"`
	// Services are the important business services that rely on it.
	Services []ServiceLink `json:"services"`
	// Subcontractors are the providers it relies on in turn.
	Subcontractors []ChainLink `json:"subcontractors"`
	// UsedBy are the providers that rely on it.
	UsedBy       []EntityRef         `json:"used_by"`
	Arrangements []store.Arrangement `json:"arrangements"`
	Gaps         []RegisterGap       `json:"gaps"`
	// Level is the worst gap, as a posture level.
	Level string `json:"level"`
}

// CTPExposure is the firm's reliance on one designated critical third party.
type CTPExposure struct {
	ProviderID   string        `json:"provider_id"`
	ProviderName string        `json:"provider_name"`
	Services     []ServiceLink `json:"services"`
	// Through are the firm's other providers that rely on it.
	Through []EntityRef `json:"through"`
	// Share is the fraction of important business services that rely on it.
	Share float64 `json:"share"`
}

// CountryShare counts arrangements delivered from, or holding data in, one
// country.
type CountryShare struct {
	Country      string `json:"country"`
	Service      int    `json:"service"`
	Data         int    `json:"data"`
	GoverningLaw int    `json:"governing_law"`
}

// ThirdPartySummary is the register in numbers.
type ThirdPartySummary struct {
	Providers          int `json:"providers"`
	FourthParties      int `json:"fourth_parties"`
	ActiveArrangements int `json:"active_arrangements"`
	Material           int `json:"material"`
	DesignatedCTPs     int `json:"designated_ctps"`
	ServicesExposed    int `json:"services_exposed"`
	ServicesTotal      int `json:"services_total"`
	Critical           int `json:"critical"`
	High               int `json:"high"`
	Medium             int `json:"medium"`
	Low                int `json:"low"`
}

// ThirdParties is the supplier register read against the map.
type ThirdParties struct {
	ValidAt     time.Time         `json:"valid_at"`
	Summary     ThirdPartySummary `json:"summary"`
	Providers   []ProviderRow     `json:"providers"`
	Gaps        []RegisterGap     `json:"gaps"`
	CTPExposure []CTPExposure     `json:"ctp_exposure"`
	Countries   []CountryShare    `json:"countries"`
}

func attrString(e graph.Entity, key string) string {
	if v, ok := e.Attributes[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func attrBool(e graph.Entity, key string) bool {
	v, _ := e.Attributes[key].(bool)
	return v
}

func ref(e graph.Entity) EntityRef { return EntityRef{ID: e.ID, Name: e.Name, Kind: e.Kind} }

var severityRank = map[string]int{
	analysis.SeverityCritical: 0, analysis.SeverityHigh: 1, analysis.SeverityMedium: 2, analysis.SeverityLow: 3,
}

func parseDay(raw string) (time.Time, bool) {
	t, err := time.Parse("2006-01-02", raw)
	return t, err == nil
}

// BuildThirdParties reads the register of arrangements against the map at
// pos. Dates are judged on the day of pos.ValidAt.
func BuildThirdParties(pos Position, arrangements []store.Arrangement) ThirdParties {
	p := pos.Projection
	today := pos.ValidAt.UTC().Truncate(24 * time.Hour)
	out := ThirdParties{
		ValidAt: pos.ValidAt, Providers: []ProviderRow{}, Gaps: []RegisterGap{},
		CTPExposure: []CTPExposure{}, Countries: []CountryShare{},
	}

	rows := map[string]*ProviderRow{}
	var order []string
	for _, e := range p.Entities() {
		if e.Kind != thirdPartyKind {
			continue
		}
		rows[e.ID] = &ProviderRow{
			ID: e.ID, Name: e.Name, Service: attrString(e, "service"), LEI: strings.ToUpper(attrString(e, "lei")),
			Country: strings.ToUpper(attrString(e, "country")), Parent: attrString(e, "ultimate_parent"),
			DesignatedCTP: attrBool(e, "designated_ctp"), Attestation: e.Attestation.Status,
			Supplies: []EntityRef{}, Services: []ServiceLink{}, Subcontractors: []ChainLink{}, UsedBy: []EntityRef{},
			Arrangements: []store.Arrangement{}, Gaps: []RegisterGap{}, Level: LevelGood,
		}
		order = append(order, e.ID)
	}

	// Who is supplied directly, and the supply chain behind each provider.
	for _, id := range order {
		row := rows[id]
		for _, r := range p.Traverse(id, graph.Dependents, 1) {
			if r.Entity.Kind == thirdPartyKind {
				row.UsedBy = append(row.UsedBy, ref(r.Entity))
			} else if r.Entity.Kind != dataAssetKind {
				row.Supplies = append(row.Supplies, ref(r.Entity))
				row.Direct = true
			}
		}
		hops := p.Walk(id, graph.Dependencies, func(r graph.Relationship) bool {
			target, ok := p.Entity(r.TargetID)
			return ok && target.Kind == thirdPartyKind
		})
		for sub, hop := range hops {
			e, _ := p.Entity(sub)
			via, _ := p.Entity(hop.From)
			row.Subcontractors = append(row.Subcontractors, ChainLink{ID: sub, Name: e.Name, Rank: hop.Depth + 1, Via: via.Name, ViaID: via.ID})
		}
		sort.Slice(row.Subcontractors, func(i, j int) bool {
			a, b := row.Subcontractors[i], row.Subcontractors[j]
			if a.Rank != b.Rank {
				return a.Rank < b.Rank
			}
			return a.Name < b.Name
		})
	}

	// Which important business services rely on each provider.
	exposed := 0
	for _, svc := range pos.Input.Services {
		reliesOnAny := false
		for _, r := range p.Traverse(svc.ID, graph.Dependencies, 0) {
			if row, ok := rows[r.Entity.ID]; ok {
				row.Services = append(row.Services, ServiceLink{ID: svc.ID, Name: svc.Name, HardPath: r.HardPath, Depth: r.Depth})
				reliesOnAny = true
			}
		}
		if reliesOnAny {
			exposed++
		}
	}

	countries := map[string]*CountryShare{}
	country := func(code string) *CountryShare {
		if countries[code] == nil {
			countries[code] = &CountryShare{Country: code}
		}
		return countries[code]
	}
	for _, a := range arrangements {
		row, ok := rows[a.ProviderEntityID]
		if !ok {
			// The provider has been retired from the map; the contract is
			// still on the register and is listed under its own name.
			continue
		}
		row.Arrangements = append(row.Arrangements, a)
		if a.Status != store.ArrangementActive {
			continue
		}
		out.Summary.ActiveArrangements++
		if a.Material {
			out.Summary.Material++
		}
		for _, c := range a.ServiceCountries {
			country(c).Service++
		}
		for _, c := range a.DataCountries {
			country(c).Data++
		}
		if a.GoverningLawCountry != "" {
			country(a.GoverningLawCountry).GoverningLaw++
		}
	}

	for _, id := range order {
		row := rows[id]
		addGap := func(typ, severity, title, detail string, a *store.Arrangement) {
			g := RegisterGap{Type: typ, Severity: severity, Title: title, Detail: detail, ProviderID: row.ID, ProviderName: row.Name}
			g.ID = typ + ":" + row.ID
			if a != nil {
				g.ArrangementID, g.Reference = a.ID, a.Reference
				g.ID = typ + ":" + a.ID
			}
			row.Gaps = append(row.Gaps, g)
		}
		active := 0
		for i := range row.Arrangements {
			a := &row.Arrangements[i]
			if a.Status != store.ArrangementActive {
				continue
			}
			active++
			arrangementGaps(a, len(row.Services), today, addGap)
		}
		supports := serviceNames(row.Services)
		rely := "rely"
		if len(row.Services) == 1 {
			rely = "relies"
		}
		switch {
		case active == 0 && len(row.Services) > 0 && row.Direct:
			addGap(GapUnregistered, analysis.SeverityHigh, "No arrangement on the register",
				fmt.Sprintf("%s %s on %s, and the register holds no active arrangement with it.", supports, rely, row.Name), nil)
		case active == 0 && len(row.Services) > 0:
			addGap(GapUnmappedFourthPty, analysis.SeverityLow, "Fourth party without an arrangement",
				fmt.Sprintf("%s %s on %s through another provider. The firm has no contract with it, so its terms are those of the provider in between.", supports, rely, row.Name), nil)
		case active == 0 && row.Direct:
			addGap(GapUnregistered, analysis.SeverityMedium, "No arrangement on the register",
				fmt.Sprintf("%s supplies part of the firm's estate, and the register holds no active arrangement with it.", row.Name), nil)
		case active > 0 && !row.Direct && len(row.UsedBy) == 0:
			addGap(GapUnmappedProvider, analysis.SeverityLow, "Arrangement with a provider nothing in the map uses",
				fmt.Sprintf("The register holds an arrangement with %s, but the map shows nothing supplied by it. Either the map is incomplete or the arrangement has ended.", row.Name), nil)
		}
		if active > 0 && row.LEI == "" {
			addGap(GapProviderIdentity, analysis.SeverityLow, "Provider has no LEI",
				fmt.Sprintf("%s has no Legal Entity Identifier recorded. Registers that identify providers by LEI cannot be completed for it.", row.Name), nil)
		}
		sort.SliceStable(row.Gaps, func(i, j int) bool { return severityRank[row.Gaps[i].Severity] < severityRank[row.Gaps[j].Severity] })
		for _, g := range row.Gaps {
			row.Level = worse(row.Level, severityLevel(g.Severity))
			switch g.Severity {
			case analysis.SeverityCritical:
				out.Summary.Critical++
			case analysis.SeverityHigh:
				out.Summary.High++
			case analysis.SeverityMedium:
				out.Summary.Medium++
			default:
				out.Summary.Low++
			}
		}
		out.Gaps = append(out.Gaps, row.Gaps...)

		if row.Direct {
			out.Summary.Providers++
		} else {
			out.Summary.FourthParties++
		}
		if row.DesignatedCTP {
			out.Summary.DesignatedCTPs++
			exposure := CTPExposure{ProviderID: row.ID, ProviderName: row.Name, Services: row.Services, Through: row.UsedBy}
			if n := len(pos.Input.Services); n > 0 {
				exposure.Share = float64(len(row.Services)) / float64(n)
			}
			out.CTPExposure = append(out.CTPExposure, exposure)
		}
		out.Providers = append(out.Providers, *row)
	}

	sort.SliceStable(out.Providers, func(i, j int) bool {
		a, b := out.Providers[i], out.Providers[j]
		if len(a.Services) != len(b.Services) {
			return len(a.Services) > len(b.Services)
		}
		return a.Name < b.Name
	})
	sort.SliceStable(out.Gaps, func(i, j int) bool {
		a, b := out.Gaps[i], out.Gaps[j]
		if severityRank[a.Severity] != severityRank[b.Severity] {
			return severityRank[a.Severity] < severityRank[b.Severity]
		}
		return a.ProviderName < b.ProviderName
	})
	sort.Slice(out.CTPExposure, func(i, j int) bool { return len(out.CTPExposure[i].Services) > len(out.CTPExposure[j].Services) })
	for _, c := range countries {
		out.Countries = append(out.Countries, *c)
	}
	sort.Slice(out.Countries, func(i, j int) bool {
		a, b := out.Countries[i], out.Countries[j]
		if a.Service+a.Data != b.Service+b.Data {
			return a.Service+a.Data > b.Service+b.Data
		}
		return a.Country < b.Country
	})
	out.Summary.ServicesExposed, out.Summary.ServicesTotal = exposed, len(pos.Input.Services)
	return out
}

func serviceNames(links []ServiceLink) string {
	names := make([]string, len(links))
	for i, l := range links {
		names[i] = l.Name
	}
	switch len(names) {
	case 0:
		return "No important business services"
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	}
	return fmt.Sprintf("%s, %s and %d more", names[0], names[1], len(names)-2)
}

// arrangementGaps raises what one active arrangement is missing. services is
// how many important business services rely on its provider.
func arrangementGaps(a *store.Arrangement, services int, today time.Time, add func(typ, severity, title, detail string, a *store.Arrangement)) {
	// What the firm relies on for an important business service is treated
	// as needing the same care as an arrangement it has judged material.
	significant := a.Material || services > 0

	if services > 0 && !a.Material {
		add(GapNotMaterial, analysis.SeverityMedium, "Supports an important business service but is not marked material",
			fmt.Sprintf("%s is recorded as not material, yet %s rely on its provider. Reassess it, or record why it is not material.",
				a.Reference, plural(services, "important business service", "important business services")), a)
	}
	switch {
	case a.Substitutability == "not_substitutable" && a.ExitPlan == "none" && significant:
		add(GapNotSubstitutable, analysis.SeverityCritical, "Cannot be substituted and has no exit plan",
			fmt.Sprintf("%s is assessed as not substitutable and has no exit plan. If the provider fails or the contract ends, the firm has no documented way out.", a.Reference), a)
	case a.ExitPlan == "none" && significant:
		add(GapNoExitPlan, analysis.SeverityHigh, "No exit plan",
			fmt.Sprintf("%s has no documented exit plan.", a.Reference), a)
	case a.ExitPlan == "documented" && significant:
		add(GapExitPlanUntested, analysis.SeverityLow, "Exit plan has not been tested",
			fmt.Sprintf("%s has an exit plan on paper that has not been tested.", a.Reference), a)
	}
	if end, ok := parseDay(a.EndDate); ok {
		days := int(end.Sub(today).Hours() / 24)
		switch {
		case days < 0:
			add(GapExpired, analysis.SeverityHigh, "Contract end date has passed",
				fmt.Sprintf("%s ended on %s and is still marked active. Renew it, or record its termination.", a.Reference, a.EndDate), a)
		case days <= expiryWarningDays:
			add(GapExpiring, analysis.SeverityMedium, fmt.Sprintf("Contract ends in %s", plural(days, "day", "days")),
				fmt.Sprintf("%s ends on %s.", a.Reference, a.EndDate), a)
		}
	}
	if review, ok := parseDay(a.NextReview); ok && review.Before(today) {
		add(GapReviewOverdue, analysis.SeverityMedium, "Review is overdue",
			fmt.Sprintf("%s was due for review on %s.", a.Reference, a.NextReview), a)
	}
	if significant {
		assessed, ok := parseDay(a.LastAssessed)
		switch {
		case !ok:
			add(GapAssessmentStale, analysis.SeverityMedium, "Materiality has never been assessed",
				fmt.Sprintf("%s has no date of assessment.", a.Reference), a)
		case int(today.Sub(assessed).Hours()/24) > assessmentMaxAgeDays:
			add(GapAssessmentStale, analysis.SeverityLow, "Materiality assessment is over a year old",
				fmt.Sprintf("%s was last assessed on %s.", a.Reference, a.LastAssessed), a)
		}
		var missing []string
		for label, value := range map[string]string{
			"substitutability": a.Substitutability, "impact of discontinuing": a.DiscontinuationImpact,
			"alternative providers": a.AlternativeProviders, "reintegration": a.Reintegration,
		} {
			if value == store.NotAssessed {
				missing = append(missing, label)
			}
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			add(GapNotAssessed, analysis.SeverityMedium, "Risk assessment is incomplete",
				fmt.Sprintf("%s has no assessment of: %s.", a.Reference, strings.Join(missing, ", ")), a)
		}
	}
}
