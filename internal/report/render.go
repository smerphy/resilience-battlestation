package report

import (
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"strings"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/analysis"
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
	"date":     func(t time.Time) string { return t.UTC().Format("2 January 2006") },
	"datetime": func(t time.Time) string { return t.UTC().Format("2 January 2006 15:04 UTC") },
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
	"duration":  func(seconds *float64) string { return analysis.FormatDuration(*seconds) },
	"join":      strings.Join,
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
	"services": func(f analysis.Finding) string {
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
