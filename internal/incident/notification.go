package incident

import (
	"fmt"
	"strings"
	"text/template"
	"time"
)

// Notification phases, following the single report completed over three
// phases in FCA PS26/2 and PRA PS7/26.
const (
	PhaseInitial      = "initial"
	PhaseIntermediate = "intermediate"
	PhaseFinal        = "final"
)

// InitialReportWindow is how long after deciding an incident is reportable
// the initial phase is due.
const InitialReportWindow = 24 * time.Hour

// FinalReportWorkingDays is how many working days after resolution the final
// phase is due.
const FinalReportWorkingDays = 30

// ValidPhase reports whether phase is one a draft can be made for.
func ValidPhase(phase string) bool {
	return phase == PhaseInitial || phase == PhaseIntermediate || phase == PhaseFinal
}

// Named is something in the map, with its kind in words.
type Named struct {
	Name string
	Kind string
}

// TimelineNote is a note or decision from the timeline.
type TimelineNote struct {
	At   time.Time
	By   string
	Text string
}

// Action is a remediation action raised against the incident.
type Action struct {
	Title  string
	Owner  string
	Due    string
	Status string
}

// Draft is everything a notification draft is written from.
type Draft struct {
	Phase       string
	Firm        string
	GeneratedAt time.Time
	GeneratedBy string

	Reference   string
	Title       string
	Description string
	Severity    string
	Status      string
	StartedAt   time.Time
	DetectedAt  time.Time
	ResolvedAt  *time.Time

	Reportability     string
	ReportabilityAt   *time.Time
	ReportabilityBy   string
	ReportabilityNote string
	InitialDueAt      *time.Time
	FinalDueAt        *time.Time

	Failing      []Named
	ThirdParties []string
	Position     Position
	Notes        []TimelineNote
	RootCause    string
	Lessons      string
	Actions      []Action
}

// Render writes the draft as plain text for a person to check, complete and
// submit through the regulator's own channel.
func (d Draft) Render() (string, error) {
	var b strings.Builder
	if err := draftTemplate.Execute(&b, d); err != nil {
		return "", fmt.Errorf("render notification draft: %w", err)
	}
	return b.String(), nil
}

// Confirmed returns the clocks a person has confirmed.
func (d Draft) Confirmed() []Clock { return d.clocks(true) }

// Predicted returns the clocks the map predicts and nobody has confirmed.
func (d Draft) Predicted() []Clock { return d.clocks(false) }

func (d Draft) clocks(confirmed bool) []Clock {
	var out []Clock
	for _, c := range d.Position.Clocks {
		if c.Confirmed == confirmed {
			out = append(out, c)
		}
	}
	return out
}

var draftTemplate = template.Must(template.New("draft").Funcs(template.FuncMap{
	"when":     func(t time.Time) string { return t.UTC().Format("2 Jan 2006 15:04 UTC") },
	"whenp":    func(t *time.Time) string { return t.UTC().Format("2 Jan 2006 15:04 UTC") },
	"duration": Duration,
	"clock":    describeClock,
	"upper":    strings.ToUpper,
	"join":     strings.Join,
	"words":    func(s string) string { return strings.ReplaceAll(s, "_", " ") },
}).Parse(`DRAFT: OPERATIONAL INCIDENT REPORT, {{upper .Phase}} PHASE
Not sent. Prepared {{when .GeneratedAt}} by {{.GeneratedBy}} from the firm's resilience map.
Check every statement, complete the marked items, and submit through the regulator's reporting channel.

FIRM
{{.Firm}}

INCIDENT
Reference:  {{.Reference}}
Title:      {{.Title}}
Severity:   {{.Severity}}
Status:     {{.Status}}
Started:    {{when .StartedAt}}
Detected:   {{when .DetectedAt}}
Resolved:   {{if .ResolvedAt}}{{whenp .ResolvedAt}}{{else}}not yet{{end}}

WHAT HAPPENED
{{if .Description}}{{.Description}}{{else}}[TO COMPLETE: a short description of the incident]{{end}}

REPORTING DECISION
{{if eq .Reportability "reportable"}}The firm decided the incident meets a reporting threshold at {{whenp .ReportabilityAt}} ({{.ReportabilityBy}}).
Reason: {{.ReportabilityNote}}
{{- if .InitialDueAt}}
Initial phase due by: {{whenp .InitialDueAt}} (24 hours from that decision){{end}}
{{- if .FinalDueAt}}
Final phase due by:   {{whenp .FinalDueAt}} (30 working days from resolution; public holidays not allowed for){{end}}
{{- else if eq .Reportability "not_reportable"}}The firm decided at {{whenp .ReportabilityAt}} ({{.ReportabilityBy}}) that the incident does not meet a reporting threshold.
Reason: {{.ReportabilityNote}}
{{- else}}[TO COMPLETE: the firm has not yet recorded whether the incident meets a reporting threshold]{{end}}

IMPORTANT BUSINESS SERVICES AFFECTED
{{- range .Confirmed}}
- {{.ServiceName}}: {{clock .}}
  {{- if .CustomerSegments}}
  Customers who use it: {{join .CustomerSegments ", "}}{{end}}
{{- else}}
None confirmed.
{{- end}}
{{- if .Predicted}}

The firm's map indicates these could also be affected. Not confirmed:
{{- range .Predicted}}
- {{.ServiceName}}{{if eq .State "degraded"}} (degraded){{end}}
{{- end}}
{{- end}}
[TO COMPLETE: number of customers and transactions affected, and the harm caused]

WHAT IS FAILING
{{- range .Failing}}
- {{.Name}} ({{.Kind}})
{{- else}}
[TO COMPLETE: nothing has been recorded as failing]
{{- end}}

THIRD PARTIES INVOLVED
{{- range .ThirdParties}}
- {{.}}
{{- else}}
None identified from the map.
{{- end}}

ACTIONS AND DECISIONS SO FAR
{{- range .Notes}}
- {{when .At}}, {{.By}}: {{.Text}}
{{- else}}
[TO COMPLETE: nothing has been noted on the timeline]
{{- end}}
{{- if eq .Phase "final"}}

ROOT CAUSE
{{if .RootCause}}{{.RootCause}}{{else}}[TO COMPLETE: the incident has not been closed with a root cause]{{end}}

LESSONS LEARNED
{{if .Lessons}}{{.Lessons}}{{else}}[TO COMPLETE: the incident has not been closed with lessons learned]{{end}}

REMEDIATION
{{- range .Actions}}
- {{.Title}}. Owner: {{.Owner}}. Due: {{.Due}}. Status: {{words .Status}}.
{{- else}}
[TO COMPLETE: no remediation actions have been raised against this incident]
{{- end}}
{{- end}}

BASIS
Operational incident reporting under FCA PS26/2 and PRA PS7/26 applies from 18 March 2027.
Before then, and alongside it, FCA Principle 11 (SUP 15.3) and PRA Fundamental Rule 7 apply.
This draft sets out the facts held in the firm's resilience map. It is not the regulators' reporting form.
`))

// describeClock puts a confirmed clock into a sentence.
func describeClock(c Clock) string {
	if c.DisruptedSince == nil {
		if c.RestoredAt != nil {
			return "degraded, now restored. The service continued to be delivered."
		}
		return "degraded. The service continues to be delivered."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "disrupted for %s", Duration(c.ElapsedSeconds))
	if c.Ongoing {
		b.WriteString(" so far and not yet restored")
	} else if c.RestoredAt != nil {
		fmt.Fprintf(&b, ", restored %s", c.RestoredAt.UTC().Format("2 Jan 2006 15:04 UTC"))
	}
	b.WriteString(". ")
	switch {
	case c.ToleranceSeconds == nil:
		b.WriteString("No impact tolerance is approved for this service.")
	case c.State == StateBreached:
		fmt.Fprintf(&b, "IMPACT TOLERANCE OF %s BREACHED", strings.ToUpper(Duration(*c.ToleranceSeconds)))
		if c.BreachAt != nil {
			fmt.Fprintf(&b, " at %s", c.BreachAt.UTC().Format("2 Jan 2006 15:04 UTC"))
		}
		b.WriteString(".")
	case c.Ongoing && c.BreachAt != nil:
		fmt.Fprintf(&b, "Within its impact tolerance of %s; that would be breached at %s.",
			Duration(*c.ToleranceSeconds), c.BreachAt.UTC().Format("2 Jan 2006 15:04 UTC"))
	default:
		fmt.Fprintf(&b, "Within its impact tolerance of %s.", Duration(*c.ToleranceSeconds))
	}
	return b.String()
}

// Duration writes a length of time in days, hours and minutes.
func Duration(seconds float64) string {
	total := int(seconds/60 + 0.5)
	if total < 1 {
		return "less than a minute"
	}
	days, hours, minutes := total/1440, total%1440/60, total%60
	var parts []string
	plural := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	if days > 0 {
		parts = append(parts, plural(days, "day"))
	}
	if hours > 0 {
		parts = append(parts, plural(hours, "hour"))
	}
	if minutes > 0 {
		parts = append(parts, plural(minutes, "minute"))
	}
	return strings.Join(parts, " ")
}
