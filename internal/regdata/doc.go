// Package regdata holds the closed lists and field tables of the regulatory
// templates the firm reports on, so that what a person records can be checked
// against them and exports can use the regulators' own words.
//
// uk_templates.go is generated from two workbooks published with PRA PS7/26
// and FCA PS26/2 on 18 March 2026, in force from 18 March 2027: the register
// of material third-party arrangements and the reporting fields document for
// operational incidents. Values are held as published, with runs of white
// space collapsed: a few cells in the workbooks contain line breaks. When a
// regulator reissues a template, regenerate the file and review the diff.
//
// dora.go holds codes from the EBA data point model for the DORA register of
// information (Implementing Regulation (EU) 2024/2956, as corrected on
// 19 September 2025).
package regdata

import "sort"

// CountryName returns the name the UK register uses for an ISO 3166-1
// alpha-2 code, or the code itself when the register's list has no entry.
func CountryName(code string) string {
	if name, ok := countryNames[code]; ok {
		return name
	}
	return code
}

// KnownCountry reports whether code is on the UK register's country list.
func KnownCountry(code string) bool {
	_, ok := countryNames[code]
	return ok
}

// Country is a country code with the register's name for it.
type Country struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// Countries returns the UK register's country list, ordered by name.
func Countries() []Country {
	out := make([]Country, 0, len(countryNames))
	for code, name := range countryNames {
		out = append(out, Country{code, name})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
