package report

import (
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"strings"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/analysis"
	"github.com/smerphy/resilience-battlestation/internal/incident"
	"github.com/smerphy/resilience-battlestation/internal/simulation"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

//go:embed self_assessment.html.tmpl
var selfAssessmentTemplate string

var gapText = map[string]string{
	"no_duration_tolerance":    "No approved maximum tolerable duration.",
	"no_accountable_executive": "No accountable executive recorded.",
}

var typeText = map[string]string{
	analysis.TypeSinglePointOfFailure: "Single point of failure",
	analysis.TypeKeyPerson:            "Key-person dependency",
	analysis.TypeRecoveryExceeds:      "Recovery slower than tolerance",
	analysis.TypeFailoverExceeds:      "Failover slower than tolerance",
	analysis.TypeRecoveryNotEvidenced: "Recovery objective missed in test",
	analysis.TypeNoRecoveryObjective:  "No recovery objective",
	analysis.TypeConcentration:        "Concentration",
	analysis.TypeUnattestedMap:        "Map not attested",
}

var tmpl = template.Must(template.New("self-assessment").Funcs(template.FuncMap{
	"date":        func(t time.Time) string { return t.UTC().Format("2 January 2006") },
	"datetime":    func(t time.Time) string { return t.UTC().Format("2 January 2006 15:04 UTC") },
	"datetimeptr": func(t *time.Time) string { return t.UTC().Format("2 January 2006 15:04 UTC") },
	"dateptr": func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.UTC().Format("2 January 2006")
	},
	"deref": func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	},
	"threshold": formatThreshold,
	"clock":     describeClock,
	"duration":  func(seconds *float64) string { return analysis.FormatDuration(*seconds) },
	"join":      strings.Join,
	"humanise": func(code string) string {
		text := strings.ReplaceAll(code, "_", " ")
		if text == "" {
			return text
		}
		return strings.ToUpper(text[:1]) + text[1:]
	},
	"outcome": func(o simulation.Outcome) string {
		switch o.Status {
		case simulation.StatusBreach:
			return "Breaches tolerance: down for " + analysis.FormatDuration(*o.DisruptionSeconds) +
				" against " + analysis.FormatDuration(*o.ToleranceSeconds)
		case simulation.StatusWithinTolerance:
			return "Within tolerance: down for " + analysis.FormatDuration(*o.DisruptionSeconds) +
				" against " + analysis.FormatDuration(*o.ToleranceSeconds)
		case simulation.StatusUndetermined:
			if o.DisruptionSeconds != nil {
				return "Down for " + analysis.FormatDuration(*o.DisruptionSeconds) + ", with no tolerance to compare against"
			}
			return "Down for an unknown time"
		case simulation.StatusDegraded:
			return "Degraded but running"
		default:
			return "Unaffected"
		}
	},
	"cause": func(o simulation.Outcome) string {
		names := make([]string, len(o.Path))
		for n, step := range o.Path {
			names[n] = step.Name
		}
		return strings.Join(names, " → ")
	},
	"actionStatus": func(a store.Remediation) string {
		text := map[string]string{"open": "Open", "in_progress": "In progress", "done": "Done", "risk_accepted": "Risk accepted"}[a.Status]
		if a.Overdue {
			text += ", overdue"
		}
		return text
	},
	"gap": func(code string) string {
		if text, ok := gapText[code]; ok {
			return text
		}
		return code
	},
	"findingType": func(code string) string {
		if text, ok := typeText[code]; ok {
			return text
		}
		return code
	},
	"title": func(s string) string {
		if s == "" {
			return s
		}
		return strings.ToUpper(s[:1]) + s[1:]
	},
	"services": func(f FindingRow) string {
		names := make([]string, len(f.Impacts))
		for i, impact := range f.Impacts {
			names[i] = impact.ServiceName
		}
		return strings.Join(names, ", ")
	},
	"path": func(i analysis.Impact) string {
		names := make([]string, len(i.Path))
		for n, step := range i.Path {
			names[n] = step.Name
		}
		return strings.Join(names, " → ")
	},
}).Parse(selfAssessmentTemplate))

// RenderHTML writes the assessment as one self-contained, printable page.
func RenderHTML(w io.Writer, a Assessment) error {
	return tmpl.Execute(w, a)
}

func formatThreshold(unit string, value float64) string {
	switch unit {
	case "seconds":
		return analysis.FormatDuration(value)
	case "GBP":
		return "£" + groupThousands(value)
	case "count":
		return groupThousands(value)
	default:
		return groupThousands(value) + " " + unit
	}
}

// groupThousands formats a whole number with comma separators.
func groupThousands(v float64) string {
	digits := fmt.Sprintf("%.0f", v)
	negative := strings.HasPrefix(digits, "-")
	digits = strings.TrimPrefix(digits, "-")
	var b strings.Builder
	for i, d := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(d)
	}
	if negative {
		return "-" + b.String()
	}
	return b.String()
}

// describeClock says how long a service was disrupted in an incident and
// where that left it against its tolerance.
func describeClock(c incident.Clock) string {
	if c.DisruptedSince == nil {
		return "Degraded. The service continued to be delivered."
	}
	text := "Disrupted for " + incident.Duration(c.ElapsedSeconds) + ". "
	switch {
	case c.ToleranceSeconds == nil:
		return text + "No impact tolerance was approved."
	case c.State == incident.StateBreached:
		return text + "Breached the tolerance of " + incident.Duration(*c.ToleranceSeconds) + "."
	default:
		return text + "Within the tolerance of " + incident.Duration(*c.ToleranceSeconds) + "."
	}
}
