package report

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/graph"
	"github.com/smerphy/resilience-battlestation/internal/regdata"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

// The DORA register of information is exported as the EBA's plain-csv
// reporting package: Implementing Regulation (EU) 2024/2956 as corrected on
// 19 September 2025, with the column codes and enumeration codes of the EBA
// data point model, framework 4.0, module DORA 1.1.0.
const (
	doraModule       = "http://www.eba.europa.eu/eu/fr/xbrl/crr/fws/dora/4.0/mod/dora.json"
	doraPackageToken = "DORA010100_DORA"

	doraNotApplicable = "Not Applicable"
	doraNoDate        = "9999-12-31"
	doraYes           = "eba_BT:x28"
	doraNo            = "eba_BT:x29"
	doraNotPerformed  = "eba_BT:x21"
	doraLEI           = "eba_qCO:qx2000"
	doraCRN           = "eba_qCO:qx2003"
	doraNoCountry     = "eba_GA:x0"
	// doraUnmappedFunction is the function reported for an ICT service that
	// supports nothing the map names as a business service.
	doraUnmappedFunction = "F1"
)

// DORATable is one template of the register of information.
type DORATable struct {
	Code    string     `json:"code"`
	Title   string     `json:"title"`
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
}

// DORARegister is the register of information for one financial entity.
type DORARegister struct {
	ValidAt  time.Time     `json:"valid_at"`
	LEI      string        `json:"lei"`
	Currency string        `json:"currency"`
	Tables   []DORATable   `json:"tables"`
	Issues   []ExportIssue `json:"issues"`
	// Blocking says an issue would make the package fail the EBA's checks.
	Blocking bool `json:"blocking"`
}

var doraTemplates = []struct {
	code, title string
	columns     []string
}{
	{"B_01.01", "Entity maintaining the register of information", []string{"c0010", "c0020", "c0030", "c0040", "c0050", "c0060"}},
	{"B_01.02", "List of entities within the scope of the register of information", []string{"c0010", "c0020", "c0030", "c0040", "c0050", "c0060", "c0070", "c0080", "c0090", "c0100", "c0110"}},
	{"B_01.03", "List of branches", []string{"c0010", "c0020", "c0030", "c0040"}},
	{"B_02.01", "Contractual arrangements: general information", []string{"c0010", "c0020", "c0030", "c0040", "c0050"}},
	{"B_02.02", "Contractual arrangements: specific information", []string{"c0010", "c0020", "c0030", "c0040", "c0050", "c0060", "c0070", "c0080", "c0090", "c0100", "c0110", "c0120", "c0130", "c0140", "c0150", "c0160", "c0170", "c0180"}},
	{"B_02.03", "List of intra-group contractual arrangements", []string{"c0010", "c0020", "c0030"}},
	{"B_03.01", "Entities signing the contractual arrangements for receiving ICT services", []string{"c0010", "c0020", "c0030"}},
	{"B_03.02", "ICT third-party service providers signing the contractual arrangements", []string{"c0010", "c0020", "c0030"}},
	{"B_03.03", "Entities signing the contractual arrangements for providing ICT services to other entities in scope", []string{"c0010", "c0020", "c0031"}},
	{"B_04.01", "Entities making use of the ICT services", []string{"c0010", "c0020", "c0030", "c0040"}},
	{"B_05.01", "ICT third-party service providers", []string{"c0010", "c0020", "c0030", "c0040", "c0050", "c0060", "c0070", "c0080", "c0090", "c0100", "c0110", "c0120"}},
	{"B_05.02", "ICT service supply chains", []string{"c0010", "c0020", "c0030", "c0040", "c0050", "c0060", "c0070"}},
	{"B_06.01", "Functions identification", []string{"c0010", "c0020", "c0030", "c0040", "c0050", "c0060", "c0070", "c0080", "c0090", "c0100"}},
	{"B_07.01", "Assessment of the ICT services", []string{"c0010", "c0020", "c0030", "c0040", "c0050", "c0060", "c0070", "c0080", "c0090", "c0100", "c0110", "c0120"}},
	{"B_99.01", "Definitions from entities making use of the ICT services", []string{"c0010", "c0020", "c0030", "c0040", "c0050", "c0060", "c0070", "c0080", "c0090", "c0100", "c0110", "c0120", "c0130", "c0140", "c0150", "c0160", "c0170", "c0180", "c0190"}},
}

var (
	doraContractType = map[string]string{"standalone": "eba_CO:x1", "overarching": "eba_CO:x2", "subsequent": "eba_CO:x3"}
	doraSensitivity  = map[string]string{"low": "eba_ZZ:x791", "medium": "eba_ZZ:x792", "high": "eba_ZZ:x793"}
	doraReliance     = map[string]string{"not_significant": "eba_ZZ:x794", "low": "eba_ZZ:x795", "material": "eba_ZZ:x796", "full": "eba_ZZ:x797"}
	doraSubstitute   = map[string]string{"not_substitutable": "eba_ZZ:x959", "highly_complex": "eba_ZZ:x960", "medium": "eba_ZZ:x961", "easy": "eba_ZZ:x962"}
	// The firm's record distinguishes impossible from highly complex; the
	// register's hardest grade is highly complex.
	doraReintegration = map[string]string{"easy": "eba_ZZ:x798", "difficult": "eba_ZZ:x966", "highly_complex": "eba_ZZ:x967", "impossible": "eba_ZZ:x967"}
	doraImpact        = map[string]string{"low": "eba_ZZ:x791", "medium": "eba_ZZ:x792", "high": "eba_ZZ:x793", store.NotAssessed: "eba_ZZ:x799"}
	doraAlternatives  = map[string]string{"yes": doraYes, "no": doraNo, store.NotAssessed: doraNotPerformed}
)

func doraCountry(code string) string {
	if code == "" {
		return ""
	}
	return "eba_GA:" + code
}

func doraHours(seconds float64) string {
	if seconds <= 0 {
		return "0"
	}
	return strconv.Itoa(int(math.Max(1, math.Ceil(seconds/3600))))
}

func doraBool(v bool) string {
	if v {
		return doraYes
	}
	return doraNo
}

func doraMoney(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// functionID gives a business service a function identifier that does not
// change between submissions: F and a number taken from the entity's id.
func functionID(entityID string) string {
	hex := strings.ReplaceAll(entityID, "-", "")
	if len(hex) >= 8 {
		if n, err := strconv.ParseUint(hex[:8], 16, 32); err == nil {
			// F1 is kept for the unmapped function.
			return "F" + strconv.FormatUint(n+2, 10)
		}
	}
	return doraUnmappedFunction
}

// BuildDORARegister lays out the firm's ICT arrangements as the register of
// information. The firm is reported as a single entity that is not part of a
// group, with no branches.
func BuildDORARegister(pos Position, tp ThirdParties, firm store.FirmProfile, objectives map[string]store.RecoveryObjective) DORARegister {
	out := DORARegister{ValidAt: pos.ValidAt, LEI: firm.LEI, Currency: firm.ReportingCurrency, Issues: []ExportIssue{}}
	rows := map[string][][]string{}
	add := func(code string, cells ...string) { rows[code] = append(rows[code], cells) }
	issue := func(blocking bool, row, field, message string) {
		out.Issues = append(out.Issues, ExportIssue{Row: row, Field: field, Message: message})
		out.Blocking = out.Blocking || blocking
	}
	day := pos.ValidAt.UTC().Format("2006-01-02")
	currency := "eba_CU:" + firm.ReportingCurrency

	lei := firm.LEI
	if lei == "" {
		issue(true, "", "B_01.01 c0010", "The firm has no LEI. Every template identifies the firm by it.")
	}
	entityType, ok := regdata.FinancialEntityTypeCode(firm.EntityType)
	if !ok {
		issue(false, "", "B_01.01 c0040", "The firm's type of entity is not one of the register's types.")
	}
	if firm.Country == "" || firm.CompetentAuthority == "" {
		issue(false, "", "B_01.01 c0030, c0050", "The firm's country or competent authority is not recorded.")
	}
	add("B_01.01", lei, firm.LegalName, doraCountry(firm.Country), entityType, firm.CompetentAuthority, day)
	assets, assetsCurrency := "", ""
	if firm.TotalAssets != nil {
		assets, assetsCurrency = doraMoney(*firm.TotalAssets), currency
	}
	// x21: an entity that is not part of a group. Dates of integration and
	// last update are not recorded, so the reporting date stands for both.
	add("B_01.02", lei, firm.LegalName, doraCountry(firm.Country), entityType, "eba_RP:x21", "", day, day, doraNoDate, assetsCurrency, assets)
	issue(false, "", "B_01.02 c0070, c0080", "The dates the firm entered the register and was last updated are not recorded; the reporting date is used.")

	// Which business services rely on each provider.
	type function struct {
		id    string
		entry store.RegistryEntry
	}
	functionsByProvider := map[string][]function{}
	for _, entry := range pos.Registry {
		for _, r := range pos.Projection.Traverse(entry.ServiceID, graph.Dependencies, 0) {
			if r.Entity.Kind == thirdPartyKind {
				functionsByProvider[r.Entity.ID] = append(functionsByProvider[r.Entity.ID], function{functionID(entry.ServiceID), entry})
			}
		}
	}

	providers := map[string]ProviderRow{}
	for _, p := range tp.Providers {
		providers[p.ID] = p
	}
	// code returns the identification code of a provider and its type.
	code := func(p ProviderRow, row string) (string, string) {
		switch e, _ := pos.Projection.Entity(p.ID); {
		case p.LEI != "":
			return p.LEI, doraLEI
		case attrString(e, "registration_number") != "":
			return attrString(e, "registration_number"), doraCRN
		}
		issue(true, row, "B_05.01 c0010", fmt.Sprintf("%s has neither an LEI nor a company registration number. A provider cannot be reported without an identification code.", p.Name))
		return doraNotApplicable, ""
	}

	reportedProviders := map[string]bool{}
	reportedFunctions := map[string]function{}
	needsUnmapped := false
	spend := map[string]float64{}

	for _, p := range tp.Providers {
		for _, a := range p.Arrangements {
			if a.Status != store.ArrangementActive || !a.ICTService {
				continue
			}
			ref := a.Reference
			providerCode, codeType := code(p, ref)
			reportedProviders[p.ID] = true
			ictType := "eba_TA:" + a.ICTServiceType

			overarching := a.OverarchingReference
			if overarching == "" {
				overarching = doraNotApplicable
			}
			cost := ""
			switch {
			case a.AnnualCost == nil:
				issue(false, ref, "B_02.01 c0050", "The annual cost is not recorded.")
			case a.Currency != firm.ReportingCurrency:
				issue(false, ref, "B_02.01 c0050", fmt.Sprintf("The annual cost is in %s, not the firm's reporting currency. It is reported as recorded and left out of the provider's total.", a.Currency))
				cost = doraMoney(*a.AnnualCost)
			default:
				cost = doraMoney(*a.AnnualCost)
				spend[p.ID] += *a.AnnualCost
			}
			add("B_02.01", ref, doraContractType[a.ArrangementType], overarching, "eba_CU:"+a.Currency, cost)

			functions := functionsByProvider[p.ID]
			if len(functions) == 0 {
				needsUnmapped = true
				functions = []function{{id: doraUnmappedFunction}}
				issue(false, ref, "B_02.02 c0050", "No business service in the map relies on this provider, so the service is reported against a function named as not mapped.")
			}
			serviceCountries := a.ServiceCountries
			if len(serviceCountries) == 0 {
				serviceCountries = []string{""}
				issue(false, ref, "B_02.02 c0130", "The country the service is provided from is not recorded; it is reported as not applicable.")
			}
			// The firm records where data is held, and reports the same
			// country for where it is managed.
			dataCountries := []string{""}
			if a.StoresData && len(a.DataCountries) > 0 {
				dataCountries = a.DataCountries
			} else if a.StoresData {
				issue(false, ref, "B_02.02 c0150", "The arrangement stores data, and where is not recorded.")
			}
			end := a.EndDate
			if end == "" {
				end = doraNoDate
			}
			notice := func(days *int, col string) string {
				if days == nil {
					issue(false, ref, "B_02.02 "+col, "A notice period is not recorded.")
					return ""
				}
				return strconv.Itoa(*days)
			}
			noticeFirm, noticeProvider := notice(a.NoticeDaysFirm, "c0100"), notice(a.NoticeDaysProvider, "c0110")
			sensitivity := ""
			if a.StoresData {
				sensitivity = doraSensitivity[a.DataSensitivity]
			}
			for _, f := range functions {
				if f.id != doraUnmappedFunction {
					reportedFunctions[f.id] = f
				}
				for _, sc := range serviceCountries {
					for _, dc := range dataCountries {
						at := func(c string) string {
							if c == "" {
								return doraNoCountry
							}
							return doraCountry(c)
						}
						add("B_02.02", ref, lei, providerCode, codeType, f.id, ictType, a.StartDate, end, "",
							noticeFirm, noticeProvider, doraCountry(a.GoverningLawCountry), at(sc), doraBool(a.StoresData),
							at(dc), at(dc), sensitivity, doraReliance[a.Reliance])
					}
				}
			}

			add("B_03.01", ref, lei, "true")
			add("B_03.02", ref, providerCode, codeType)
			add("B_04.01", ref, lei, "eba_ZZ:x839", doraNotApplicable)

			// Rank 1 names the provider as its own recipient, as the EBA's
			// guidance asks, because the recipient is part of the key.
			add("B_05.02", ref, ictType, providerCode, codeType, "1", providerCode, codeType)
			for _, sub := range p.Subcontractors {
				subRow, known := providers[sub.ID]
				via, viaKnown := providers[sub.ViaID]
				if !known || !viaKnown {
					continue
				}
				subCode, subType := code(subRow, ref)
				viaCode, viaType := code(via, ref)
				reportedProviders[sub.ID] = true
				add("B_05.02", ref, ictType, subCode, subType, strconv.Itoa(sub.Rank), viaCode, viaType)
			}

			reason := ""
			if a.Substitutability == "not_substitutable" || a.Substitutability == "highly_complex" {
				noAlternatives := a.AlternativeProviders == "no"
				hardToMove := a.Reintegration == "difficult" || a.Reintegration == "highly_complex" || a.Reintegration == "impossible"
				switch {
				case noAlternatives && hardToMove:
					reason = "eba_ZZ:x965"
				case noAlternatives:
					reason = "eba_ZZ:x963"
				case hardToMove:
					reason = "eba_ZZ:x964"
				default:
					issue(false, ref, "B_07.01 c0060", "The provider is hard to substitute, and the record does not show whether that is for lack of alternatives or difficulty of moving.")
				}
			}
			if a.Substitutability == store.NotAssessed {
				issue(false, ref, "B_07.01 c0050", "Substitutability has not been assessed.")
			}
			if a.Reintegration == store.NotAssessed {
				issue(false, ref, "B_07.01 c0090", "The possibility of reintegration has not been assessed.")
			}
			audit := a.LastAudit
			if audit == "" {
				audit = doraNoDate
			}
			add("B_07.01", ref, providerCode, codeType, ictType, doraSubstitute[a.Substitutability], reason, audit,
				doraBool(a.ExitPlan != "none"), doraReintegration[a.Reintegration], doraImpact[a.DiscontinuationImpact],
				doraAlternatives[a.AlternativeProviders], a.AlternativeProviderNames)
		}
	}

	ids := make([]string, 0, len(reportedProviders))
	for id := range reportedProviders {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return providers[ids[i]].Name < providers[ids[j]].Name })
	for _, id := range ids {
		p := providers[id]
		e, _ := pos.Projection.Entity(id)
		providerCode, codeType := code(p, "")
		person := "eba_CT:x212"
		if attrString(e, "person_type") == "individual" {
			person = "eba_CT:x213"
		}
		if p.Country == "" {
			issue(false, "", "B_05.01 c0080", fmt.Sprintf("%s has no country of headquarters recorded.", p.Name))
		}
		total, totalCurrency := "", ""
		if v, ok := spend[id]; ok {
			total, totalCurrency = doraMoney(v), currency
		}
		parent, parentType := strings.ToUpper(attrString(e, "ultimate_parent_lei")), ""
		if parent != "" {
			parentType = doraLEI
		} else {
			issue(false, "", "B_05.01 c0110", fmt.Sprintf("%s has no ultimate parent recorded. Where it is its own ultimate parent, repeat its code.", p.Name))
		}
		add("B_05.01", providerCode, codeType, "", "", p.Name, p.Name, person, doraCountry(p.Country), totalCurrency, total, parent, parentType)
	}

	functionIDs := make([]string, 0, len(reportedFunctions))
	for id := range reportedFunctions {
		functionIDs = append(functionIDs, id)
	}
	sort.Slice(functionIDs, func(i, j int) bool {
		return reportedFunctions[functionIDs[i]].entry.ServiceName < reportedFunctions[functionIDs[j]].entry.ServiceName
	})
	seenNames := map[string]string{}
	for _, id := range functionIDs {
		f := reportedFunctions[id]
		if other, clash := seenNames[id]; clash {
			issue(true, "", "B_06.01 c0010", fmt.Sprintf("%s and %s were given the same function identifier.", other, f.entry.ServiceName))
		}
		seenNames[id] = f.entry.ServiceName
		e, _ := pos.Projection.Entity(f.entry.ServiceID)
		activity := attrString(e, "licensed_activity")
		if activity == "" {
			issue(false, "", "B_06.01 c0020", fmt.Sprintf("%s has no licensed activity recorded.", f.entry.ServiceName))
		}
		critical, reasons, assessed := doraNo, "", doraNoDate
		if d := f.entry.Designation; d != nil {
			critical, reasons = doraYes, truncate(d.Rationale, 300)
			if d.DecidedAt != nil {
				assessed = d.DecidedAt.UTC().Format("2006-01-02")
			}
		}
		rto, rpo := "0", "0"
		if o, ok := objectives[f.entry.ServiceID]; ok {
			rto = doraHours(o.RTOSeconds)
			if o.RPOSeconds != nil {
				rpo = doraHours(*o.RPOSeconds)
			}
		}
		add("B_06.01", id, activity, f.entry.ServiceName, lei, critical, reasons, assessed, rto, rpo, "eba_ZZ:x799")
	}
	if len(functionIDs) > 0 {
		issue(false, "", "B_06.01 c0100", "The impact of discontinuing each function is not recorded; it is reported as not assessed.")
	}
	if needsUnmapped {
		add("B_06.01", doraUnmappedFunction, "", "Functions not mapped to a business service", lei, doraNotPerformed, "", doraNoDate, "0", "0", "eba_ZZ:x799")
	}
	// One row of definitions, which the firm writes itself.
	add("B_99.01", make([]string, 19)...)
	issue(false, "", "B_99.01", "The firm's own definitions of the grades it uses are not recorded. Complete the row.")

	for _, t := range doraTemplates {
		table := DORATable{Code: t.code, Title: t.title, Columns: t.columns, Rows: rows[t.code]}
		if table.Rows == nil {
			table.Rows = [][]string{}
		}
		out.Tables = append(out.Tables, table)
	}
	return out
}

// PackageName is the name of the reporting package, without the extension.
func (r DORARegister) PackageName(country string, created time.Time) string {
	lei := r.LEI
	if lei == "" {
		lei = "MISSINGLEI0000000000"
	}
	if country == "" {
		country = "XX"
	}
	return fmt.Sprintf("%s.IND_%s_%s_%s_%s", lei, country, doraPackageToken,
		r.ValidAt.UTC().Format("2006-01-02"), created.UTC().Format("20060102150405")+"000")
}

// WritePackage writes the register as the EBA's plain-csv reporting package.
func (r DORARegister) WritePackage(w io.Writer, name string) error {
	zw := zip.NewWriter(w)
	file := func(path string, content []byte) error {
		f, err := zw.Create(name + "/" + path)
		if err != nil {
			return err
		}
		_, err = f.Write(content)
		return err
	}
	table := func(records [][]string) ([]byte, error) {
		var b bytes.Buffer
		cw := csv.NewWriter(&b)
		if err := cw.WriteAll(records); err != nil {
			return nil, err
		}
		return b.Bytes(), cw.Error()
	}
	lei := r.LEI
	if lei == "" {
		lei = "MISSINGLEI0000000000"
	}
	if err := file("META-INF/reportPackage.json", []byte(`{"documentInfo":{"documentType":"https://xbrl.org/report-package/2023"}}`)); err != nil {
		return err
	}
	if err := file("reports/report.json", []byte(`{"documentInfo":{"documentType":"https://xbrl.org/2021/xbrl-csv","extends":["`+doraModule+`"]}}`)); err != nil {
		return err
	}
	parameters, err := table([][]string{
		{"name", "value"},
		{"entityID", "rs:" + lei + ".IND"},
		{"refPeriod", r.ValidAt.UTC().Format("2006-01-02")},
		{"baseCurrency", "iso4217:" + r.Currency},
		{"decimalsInteger", "0"},
		{"decimalsMonetary", "-3"},
	})
	if err != nil {
		return err
	}
	if err := file("reports/parameters.csv", parameters); err != nil {
		return err
	}
	indicators := [][]string{{"templateID", "reported"}}
	for _, t := range r.Tables {
		indicators = append(indicators, []string{t.Code, "true"})
	}
	content, err := table(indicators)
	if err != nil {
		return err
	}
	if err := file("reports/FilingIndicators.csv", content); err != nil {
		return err
	}
	for _, t := range r.Tables {
		content, err := table(append([][]string{t.Columns}, t.Rows...))
		if err != nil {
			return err
		}
		if err := file("reports/"+strings.ToLower(t.Code)+".csv", content); err != nil {
			return err
		}
	}
	return zw.Close()
}
