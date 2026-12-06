package regdata

import "strings"

// Coded is a member of a closed list: its code in the EBA data point model
// and its label.
type Coded struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

// ICTServiceTypes is Annex III of the implementing regulation: the types of
// ICT service. The code is used as held; the data point model prefixes it
// with "eba_TA:".
var ICTServiceTypes = []Coded{
	{"S01", "ICT project management"},
	{"S02", "ICT development"},
	{"S03", "ICT help desk and first level support"},
	{"S04", "ICT security management services"},
	{"S05", "Provision of data"},
	{"S06", "Data analysis"},
	{"S07", "ICT, facilities and hosting services (excluding cloud services)"},
	{"S08", "Computation"},
	{"S09", "Non-cloud data storage"},
	{"S10", "Telecom carrier"},
	{"S11", "Network infrastructure"},
	{"S12", "Hardware and physical devices"},
	{"S13", "Software licencing (excluding SaaS)"},
	{"S14", "ICT operation management (including maintenance)"},
	{"S15", "ICT consulting"},
	{"S16", "ICT risk management"},
	{"S17", "Cloud services: IaaS"},
	{"S18", "Cloud services: PaaS"},
	{"S19", "Cloud services: SaaS"},
}

// FinancialEntityTypes is the type of financial entity reported in template
// B_01.01, column c0040.
var FinancialEntityTypes = []Coded{
	{"eba_CT:x12", "Credit institution"},
	{"eba_CT:x300", "Payment institution"},
	{"eba_CT:x301", "Account information service provider"},
	{"eba_CT:x302", "Electronic money institution"},
	{"eba_CT:x599", "Investment firm"},
	{"eba_CT:x303", "Crypto-asset service provider"},
	{"eba_CT:x310", "Issuer of asset-referenced tokens"},
	{"eba_CT:x304", "Central securities depository"},
	{"eba_CT:x643", "Central counterparty"},
	{"eba_CT:x305", "Trading venue"},
	{"eba_CT:x306", "Trade repository"},
	{"eba_CT:x307", "Manager of alternative investment funds"},
	{"eba_CT:x639", "Management company"},
	{"eba_CT:x308", "Data reporting service provider"},
	{"eba_CT:x309", "Insurance or reinsurance undertaking"},
	{"eba_CT:x320", "Insurance, reinsurance or ancillary insurance intermediary"},
	{"eba_CT:x311", "Institution for occupational retirement provision"},
	{"eba_CT:x312", "Credit rating agency"},
	{"eba_CT:x313", "Administrator of critical benchmarks"},
	{"eba_CT:x314", "Crowdfunding service provider"},
	{"eba_CT:x315", "Securitisation repository"},
	{"eba_CT:x316", "Other financial entity"},
}

// FinancialEntityTypeCode returns the data point model code for a type of
// financial entity given as a code or a label, in any letter case.
func FinancialEntityTypeCode(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, t := range FinancialEntityTypes {
		if s == strings.ToLower(t.Code) || s == strings.ToLower(t.Label) {
			return t.Code, true
		}
	}
	return "", false
}
