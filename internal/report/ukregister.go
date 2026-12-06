package report

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/regdata"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

// The UK register's placeholders for a value that does not exist.
const (
	ukNotApplicable = "N/A"
	ukEvergreen     = "9999-12-31"
	ukNeverDone     = "9999-01-01"
)

// ExportIssue is something a person must complete or check before an export
// is submitted.
type ExportIssue struct {
	// Row identifies the arrangement, or is empty for the submission header.
	Row     string `json:"row"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

// UKRegister is the annual register of material third-party arrangements,
// laid out as the regulators' template.
type UKRegister struct {
	ValidAt time.Time `json:"valid_at"`
	// Header holds fields 1.01 to 1.06, and Columns the fields from 2.01.
	Header  []UKRegisterValue       `json:"header"`
	Columns []regdata.RegisterField `json:"columns"`
	// Rows hold one value per column.
	Rows   [][]string    `json:"rows"`
	Issues []ExportIssue `json:"issues"`
}

// UKRegisterValue is one field of the submission header.
type UKRegisterValue struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

var ukOutcome = map[string]string{
	"not_done": "Not done", "satisfactory": "Satisfactory", "non_satisfactory": "Non-satisfactory", "ongoing": "Ongoing",
}

var ukCloud = map[string]string{"non_cloud": "Non-cloud", "public": "Public", "private": "Private", "hybrid": "Hybrid"}

// The UK register has three grades of substitutability and of reintegration.
// The firm's own record has more, so the middle grades map to the harder
// neighbour.
var ukSubstitutability = map[string]string{
	"easy": "Easily substitutable", "medium": "Highly complex substitutability",
	"highly_complex": "Highly complex substitutability", "not_substitutable": "Not substitutable",
}

var ukReintegration = map[string]string{
	"easy": "Easy", "difficult": "Difficult", "highly_complex": "Difficult", "impossible": "Impossible",
}

var ukImpact = map[string]string{"low": "Low", "medium": "Medium", "high": "High"}

func yesNo(v bool) string {
	if v {
		return "Yes"
	}
	return "No"
}

func countryNames(codes []string) string {
	names := make([]string, len(codes))
	for i, c := range codes {
		names[i] = regdata.CountryName(c)
	}
	return strings.Join(names, "; ")
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// BuildUKRegister lays out the firm's material arrangements as the register
// template. submission numbers the submission for this reporting date, from 1.
func BuildUKRegister(tp ThirdParties, firm store.FirmProfile, submission int) UKRegister {
	out := UKRegister{ValidAt: tp.ValidAt, Rows: [][]string{}, Issues: []ExportIssue{}}
	issue := func(row, field, message string) {
		out.Issues = append(out.Issues, ExportIssue{Row: row, Field: field, Message: message})
	}
	required := func(row, field, value string) string {
		if value == "" {
			issue(row, field, "Not recorded. The register requires it.")
		}
		return value
	}

	groupFRN := firm.GroupFRN
	if groupFRN == "" {
		groupFRN = ukNotApplicable
	}
	header := map[string]string{
		"1.01": tp.ValidAt.UTC().Format("2006-01-02"), "1.02": strconv.Itoa(submission),
		"1.03": "Annual Material Third Party Register", "1.04": firm.LegalName,
		"1.05": required("", "1.05", firm.FRN), "1.06": groupFRN,
	}
	for _, f := range regdata.RegisterFields {
		if v, ok := header[f.ID]; ok {
			out.Header = append(out.Header, UKRegisterValue{ID: f.ID, Name: f.Name, Value: v})
		} else {
			out.Columns = append(out.Columns, f)
		}
	}

	for _, provider := range tp.Providers {
		for _, a := range provider.Arrangements {
			if a.Status != store.ArrangementActive || !a.Material {
				continue
			}
			row := a.Reference
			v := map[string]string{}
			v["2.01"] = a.Reference
			v["2.04"] = map[bool]string{true: "Outsourcing", false: "Non-outsourcing"}[a.Outsourcing]
			v["2.05"] = required(row, "2.05", a.ServiceType)
			v["2.06"] = ukCloud[a.CloudDeployment]
			description := a.Title
			if a.Description != "" {
				description += ": " + a.Description
			}
			v["2.07"] = truncate(description, 255)
			v["2.09"] = a.StartDate
			v["2.10"] = a.ServiceStartDate
			v["2.11"] = a.EndDate
			if a.EndDate == "" {
				v["2.11"] = ukEvergreen
			}
			v["2.12"], v["2.13"] = "", ""
			if a.NoticeDaysProvider != nil {
				v["2.12"] = strconv.Itoa(*a.NoticeDaysProvider)
			}
			if a.NoticeDaysFirm != nil {
				v["2.13"] = strconv.Itoa(*a.NoticeDaysFirm)
			}
			required(row, "2.12", v["2.12"])
			required(row, "2.13", v["2.13"])
			v["2.14"] = required(row, "2.14", countryNames(nonEmpty(a.GoverningLawCountry)))

			v["3.01"] = required(row, "3.01", strings.Join(a.MaterialityReasons, "; "))
			v["3.02"] = required(row, "3.02", a.LastAssessed)
			v["3.03"] = required(row, "3.03", a.FunctionCategory)
			v["3.04"] = yesNo(len(provider.Services) > 0)
			if len(provider.Services) > 0 {
				names := make([]string, len(provider.Services))
				for i, s := range provider.Services {
					names[i] = s.Name
				}
				v["3.05"] = truncate(strings.Join(names, "; "), 255)
				v["3.06"] = yesNo(a.CoreToService)
				// The firm records one tolerance per service, not one per
				// regulatory objective, so these are left for a person.
				issue(row, "3.07-3.12", "Impact tolerances by regulatory objective are not recorded. Enter the tolerance in hours under each objective that applies, and N/A under the rest.")
			} else {
				for _, id := range []string{"3.07", "3.08", "3.09", "3.10", "3.11", "3.12"} {
					v[id] = ukNotApplicable
				}
			}
			if a.StoresData {
				v["3.13"] = required(row, "3.13", countryNames(a.DataCountries))
			} else {
				issue(row, "3.13", "The arrangement is recorded as storing no data, and the register has no value for that. Confirm what to enter.")
			}
			v["3.14"] = required(row, "3.14", countryNames(a.ServiceCountries))
			switch {
			case a.AnnualCost == nil:
				required(row, "3.15", "")
			case a.Currency != "GBP":
				issue(row, "3.15", fmt.Sprintf("The annual cost is recorded in %s. The register asks for pounds sterling: convert %s.", a.Currency, strconv.FormatFloat(*a.AnnualCost, 'f', -1, 64)))
			default:
				v["3.15"] = strconv.FormatFloat(*a.AnnualCost, 'f', -1, 64)
			}

			for _, check := range []struct{ dateID, outcomeID, date, outcome string }{
				{"4.01", "4.02", a.RiskAssessmentDate, a.RiskAssessmentOutcome},
				{"4.04", "4.05", a.LastAudit, a.AuditOutcome},
				{"4.06", "4.07", a.FinancialDDDate, a.FinancialDDOutcome},
				{"4.08", "4.09", a.CyberDDDate, a.CyberDDOutcome},
			} {
				v[check.dateID], v[check.outcomeID] = check.date, ukOutcome[check.outcome]
				if check.date == "" {
					v[check.dateID] = ukNeverDone
				}
			}
			v["4.03"] = truncate(a.RiskAssessmentNote, 255)
			v["4.10"] = yesNo(a.Compliant)
			v["4.11"] = truncate(a.ComplianceNote, 255)
			if !a.Compliant {
				required(row, "4.11", v["4.11"])
			}
			v["4.12"] = yesNo(a.SMFSignedOff)
			v["4.13"] = a.GovernanceCommittee
			if !a.SMFSignedOff {
				required(row, "4.13", v["4.13"])
			}
			v["4.14"] = required(row, "4.14", a.GovernanceApproved)
			v["5.01"] = required(row, "5.01", ukSubstitutability[a.Substitutability])
			v["5.02"] = required(row, "5.02", ukReintegration[a.Reintegration])
			v["5.03"] = required(row, "5.03", ukImpact[a.DiscontinuationImpact])

			// The provider the firm contracts with, then the mapped supply
			// chain behind it, one row per provider.
			rank := 1
			if a.Intragroup {
				rank = 0
			}
			lei := provider.LEI
			if lei == "" {
				lei = ukNotApplicable
			}
			chain := []struct {
				name, lei string
				rank      int
			}{{provider.Name, lei, rank}}
			for _, sub := range provider.Subcontractors {
				subLEI := ukNotApplicable
				for _, other := range tp.Providers {
					if other.ID == sub.ID && other.LEI != "" {
						subLEI = other.LEI
					}
				}
				chain = append(chain, struct {
					name, lei string
					rank      int
				}{sub.Name, subLEI, sub.Rank})
			}
			for _, link := range chain {
				v["2.02"], v["2.03"], v["2.08"] = link.name, link.lei, strconv.Itoa(link.rank)
				cells := make([]string, len(out.Columns))
				for i, col := range out.Columns {
					cells[i] = v[col.ID]
				}
				out.Rows = append(out.Rows, cells)
			}
		}
	}
	return out
}

func nonEmpty(values ...string) []string {
	out := []string{}
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// WriteCSV writes the register's rows under two heading rows, the field ids
// and the field names, in the order of the template's data sheet.
func (r UKRegister) WriteCSV(w io.Writer) error {
	cw := csv.NewWriter(w)
	ids, names := make([]string, len(r.Columns)), make([]string, len(r.Columns))
	for i, c := range r.Columns {
		ids[i], names[i] = c.ID, c.Name
	}
	if err := cw.Write(ids); err != nil {
		return err
	}
	if err := cw.Write(names); err != nil {
		return err
	}
	for _, row := range r.Rows {
		safe := make([]string, len(row))
		for i, cell := range row {
			safe[i] = spreadsheetSafe(cell)
		}
		if err := cw.Write(safe); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// spreadsheetSafe stops a spreadsheet reading a cell of text as a formula.
func spreadsheetSafe(cell string) string {
	if cell != "" && strings.ContainsRune("=+-@\t\r", rune(cell[0])) {
		return "'" + cell
	}
	return cell
}
