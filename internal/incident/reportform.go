package incident

import (
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/regdata"
)

// How a field of the report form stands.
const (
	// FieldFilled is a value taken from the record.
	FieldFilled = "filled"
	// FieldSuggested is a value worked out from the record, for a person to
	// confirm against the form's list.
	FieldSuggested = "suggested"
	// FieldToComplete is a field the record does not hold.
	FieldToComplete = "to_complete"
	// FieldNotApplicable is a field the form does not ask for at this phase.
	FieldNotApplicable = "not_applicable"
)

// What the form asks of a field at one phase.
const (
	RequirementRequired    = "required"
	RequirementOptional    = "optional"
	RequirementConditional = "conditional"
	RequirementNone        = "not_applicable"
	RequirementAutomatic   = "automatic"
)

// FormField is one field of the operational incident report.
type FormField struct {
	Number      int    `json:"number"`
	Section     string `json:"section"`
	Name        string `json:"name"`
	Requirement string `json:"requirement"`
	Value       string `json:"value"`
	State       string `json:"state"`
	Note        string `json:"note,omitempty"`
}

// Form is the main form of the operational incident report at one phase, as
// far as the record can complete it.
type Form struct {
	Phase       string      `json:"phase"`
	GeneratedAt time.Time   `json:"generated_at"`
	Fields      []FormField `json:"fields"`
	// Outstanding counts required fields that are not filled.
	Outstanding int `json:"outstanding"`
}

// FailingResource is something named as failing in the incident.
type FailingResource struct {
	Name   string
	Kind   string
	Pillar string
	// LEI is set for a third party that has one recorded.
	LEI string
}

// FormInput is what the report form is completed from.
type FormInput struct {
	Phase       string
	Now         time.Time
	Status      string
	Title       string
	Description string
	Severity    string
	Source      string
	StartedAt   time.Time
	DetectedAt  time.Time
	ResolvedAt  *time.Time
	ClosedAt    *time.Time
	RootCause   string
	Lessons     string
	// ReportabilityNote is why the firm decided the incident is reportable.
	ReportabilityNote string
	Position          Position
	// Designated holds the ids of the important business services.
	Designated map[string]bool
	Failing    []FailingResource
	Actions    []Action
}

// requirement reads the template's wording for one phase.
func requirement(raw string, resolved bool) string {
	lower := strings.ToLower(raw)
	if i := strings.Index(lower, "(if incident status"); i >= 0 {
		// Two clauses: the first applies while open, the second once resolved.
		first, rest := lower[:i], lower[i:]
		second := rest
		if j := strings.Index(rest, ")"); j >= 0 {
			second = rest[j+1:]
		}
		if resolved {
			lower = second
		} else {
			lower = first
		}
	}
	switch {
	case strings.Contains(lower, "pre-populated"):
		return RequirementAutomatic
	case strings.Contains(lower, "conditional") && !strings.Contains(lower, "optional"):
		return RequirementConditional
	case strings.Contains(lower, "n/a"):
		return RequirementNone
	case strings.HasPrefix(strings.TrimSpace(lower), "optional"):
		// "Optional; Required (Conditional; PSD2)" is optional unless the
		// firm reports as a payment service provider.
		return RequirementOptional
	case strings.Contains(lower, "required"):
		return RequirementRequired
	}
	return RequirementOptional
}

func isoTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }

func wholeHours(seconds float64) string {
	return strconv.Itoa(int(math.Ceil(seconds / 3600)))
}

// BuildForm completes the report form from the incident record. It fills
// what the record holds, suggests what can be worked out, and marks the rest
// for a person.
func BuildForm(in FormInput) Form {
	resolved := in.ResolvedAt != nil
	values := map[int]FormField{}
	set := func(n int, state, value, note string) { values[n] = FormField{Value: value, State: state, Note: note} }

	set(2, FieldFilled, map[string]string{"open": "Open", "resolved": "Resolved", "closed": "Closed"}[in.Status], "")
	if in.ReportabilityNote != "" {
		set(3, FieldToComplete, "", "The firm's reason for reporting: "+in.ReportabilityNote)
	}
	set(6, FieldFilled, in.Title, "")
	if in.Description != "" {
		set(7, FieldFilled, in.Description, "")
	}
	if rating, ok := map[string]string{"sev1": "High", "sev2": "Medium", "sev3": "Low", "sev4": "Low"}[in.Severity]; ok {
		set(8, FieldSuggested, rating, "Mapped from the firm's "+in.Severity+" rating. Confirm it.")
	}
	set(9, FieldFilled, isoTime(in.DetectedAt), "")
	if in.Source != "" && in.Source != "manual" {
		set(16, FieldToComplete, "", "The incident was raised by "+in.Source+".")
	}
	end := in.Now
	if resolved {
		set(17, FieldFilled, isoTime(*in.ResolvedAt), "")
		end = *in.ResolvedAt
	}
	set(18, FieldFilled, isoTime(in.StartedAt), "")
	set(19, FieldFilled, wholeHours(end.Sub(in.StartedAt).Seconds()), "Worked out by the regulators' system from the times above.")

	var services, disruption []string
	anyDesignated, anyOther := false, false
	maxElapsed, maxShare, haveShare := 0.0, 0.0, false
	var segments []string
	for _, c := range in.Position.Clocks {
		if !c.Confirmed {
			continue
		}
		services = append(services, c.ServiceName)
		if in.Designated[c.ServiceID] {
			anyDesignated = true
		} else {
			anyOther = true
		}
		kind := "Availability Loss - Total"
		if c.State == StateDegraded {
			kind = "Availability Loss - Degradation"
		}
		if !contains(disruption, kind) {
			disruption = append(disruption, kind)
		}
		maxElapsed = math.Max(maxElapsed, c.ElapsedSeconds)
		if c.ToleranceSeconds != nil && *c.ToleranceSeconds > 0 {
			haveShare = true
			maxShare = math.Max(maxShare, c.ElapsedSeconds / *c.ToleranceSeconds)
		}
		for _, s := range c.CustomerSegments {
			if !contains(segments, s) {
				segments = append(segments, s)
			}
		}
	}
	if len(services) > 0 {
		set(5, FieldSuggested, "Disruption", "A person confirmed disruption to a business service. Add data loss if it applies.")
		set(20, FieldFilled, strings.Join(services, "; "), "")
		set(22, FieldSuggested, strings.Join(disruption, "; "), "From the confirmed impacts: disrupted is reported as total loss, degraded as degradation.")
		classification, note := "Yes", ""
		if !anyDesignated {
			classification = "No"
		} else if anyOther {
			note = "Some of the affected services are not designated as important business services."
		}
		set(23, FieldFilled, classification, note)
		if haveShare {
			set(24, FieldFilled, strconv.Itoa(int(math.Min(100, math.Round(maxShare*100)))),
				"The largest share of an impact tolerance used by any affected service. The form allows at most 100.")
		}
		if resolved || in.Phase == PhaseFinal {
			set(25, FieldFilled, wholeHours(maxElapsed), "The longest confirmed disruption to any one service.")
		}
		if len(segments) > 0 {
			sort.Strings(segments)
			set(32, FieldToComplete, "", "Customer groups who use the affected services: "+strings.Join(segments, ", ")+".")
		}
	}
	if in.RootCause != "" {
		set(34, FieldToComplete, "", "The firm's root cause: "+in.RootCause)
	}

	var providers, leis, resources []string
	technology := false
	for _, f := range in.Failing {
		if f.Kind == "third_party" {
			providers = append(providers, f.Name)
			lei := f.LEI
			if lei == "" {
				lei = "N/A"
			}
			leis = append(leis, lei)
		}
		resource := map[string]string{"people": "People", "facilities": "Property"}[f.Pillar]
		if f.Pillar == "technology" {
			technology = true
		}
		if resource != "" && !contains(resources, resource) {
			resources = append(resources, resource)
		}
	}
	if len(providers) > 0 {
		set(35, FieldSuggested, "Third Party", "A third party is named as failing. Confirm where the incident began.")
		set(36, FieldFilled, strings.Join(providers, "; "), "")
		set(37, FieldFilled, strings.Join(leis, "; "), "")
	}
	if len(resources) > 0 || technology {
		note := ""
		if technology {
			note = "Technology is named as failing: choose hardware or software from the form's list."
		}
		state := FieldSuggested
		if len(resources) == 0 {
			state = FieldToComplete
		}
		set(39, state, strings.Join(resources, "; "), note)
	}
	if in.ClosedAt != nil {
		set(38, FieldFilled, isoTime(*in.ClosedAt), "")
	}
	if in.Lessons != "" {
		set(41, FieldFilled, in.Lessons, "")
	}
	if len(in.Actions) > 0 {
		lines := make([]string, len(in.Actions))
		for i, a := range in.Actions {
			lines[i] = fmt.Sprintf("%s: %s (%s)", a.Due, a.Title, a.Owner)
		}
		set(42, FieldFilled, strings.Join(lines, "\n"), "One entry per remediation action, with its due date.")
	}

	form := Form{Phase: in.Phase, GeneratedAt: in.Now}
	for _, f := range regdata.IncidentFields {
		raw := map[string]string{PhaseInitial: f.Initial, PhaseIntermediate: f.Intermediate, PhaseFinal: f.Final}[in.Phase]
		field := FormField{Number: f.Number, Section: f.Section, Name: f.Name, Requirement: requirement(raw, resolved), State: FieldToComplete}
		if v, ok := values[f.Number]; ok {
			field.Value, field.State, field.Note = v.Value, v.State, v.Note
		}
		switch {
		case field.Requirement == RequirementNone:
			field.Value, field.State = "", FieldNotApplicable
		case field.Requirement == RequirementConditional && field.Value == "":
			// Asked only when the incident began at a third party.
			field.State = FieldNotApplicable
		case field.Requirement == RequirementRequired && field.State == FieldToComplete:
			form.Outstanding++
		}
		form.Fields = append(form.Fields, field)
	}
	return form
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// WriteCSV writes the form as a worksheet: one row per field.
func (f Form) WriteCSV(w io.Writer) error {
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{"Number", "Section", "Field", "Requirement at the " + f.Phase + " phase", "Value", "State", "Note"}); err != nil {
		return err
	}
	for _, field := range f.Fields {
		value := field.Value
		if value != "" && strings.ContainsRune("=+-@\t\r", rune(value[0])) {
			value = "'" + value
		}
		if err := cw.Write([]string{strconv.Itoa(field.Number), field.Section, field.Name,
			strings.ReplaceAll(field.Requirement, "_", " "), value, strings.ReplaceAll(field.State, "_", " "), field.Note}); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}
