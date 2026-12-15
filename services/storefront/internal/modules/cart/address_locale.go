package cart

import (
	"regexp"
	"strings"
	"sync"

	"tabcommerce.io/storefront/internal/storeapi"
)

/*
BSD 3-Clause License

Copyright (c) 2016, MIRUMEE SOFTWARE SP. Z O.O. SP.K.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

1. Redistributions of source code must retain the above copyright notice, this
   list of conditions and the following disclaimer.

2. Redistributions in binary form must reproduce the above copyright notice,
   this list of conditions and the following disclaimer in the documentation
   and/or other materials provided with the distribution.

3. Neither the name of the copyright holder nor the names of its
   contributors may be used to endorse or promote products derived from
   this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE
FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL
DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR
SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER
CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY,
OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
*/

// Address field sequence and postal syntax from google-i18n-address 3.1.1.
// N = name, O = organization, A = street, C = city, S = state, Z = postcode.
type addressPolicy struct {
	layout, required string
	postal           *postalPattern
}

type postalPattern struct {
	source   string
	compiled func() *regexp.Regexp
}

func (p *postalPattern) MatchString(s string) bool { return p.compiled().MatchString(s) }

// Populated only by the static country table during package initialization.
// Sending the pattern to a form does not need the compiled regexp.
var postalPatterns = map[string]*postalPattern{}

func postal(source string) *postalPattern {
	if p := postalPatterns[source]; p != nil {
		return p
	}
	p := &postalPattern{source, sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(source) })}
	postalPatterns[source] = p
	return p
}

var addressPolicies = map[string]addressPolicy{
	"AC": {"NOACZ", "AC", postal(`^(?:ASCN 1ZZ)$`)},
	"AD": {"NOAZC", "AC", postal(`^(?:AD[1-7]0\d)$`)},
	"AE": {"NOAS", "AS", nil},
	"AF": {"NOACZ", "AC", postal(`^(?:\d{4})$`)},
	"AG": {"NOAC", "A", nil},
	"AI": {"NOACZ", "AC", postal(`^(?:(?:AI-)?2640)$`)},
	"AL": {"NOAZC", "AC", postal(`^(?:\d{4})$`)},
	"AM": {"NOAZCS", "AC", postal(`^(?:(?:37)?\d{4})$`)},
	"AO": {"NOAC", "AC", nil},
	"AQ": {"NOAC", "AC", nil},
	"AR": {"NOAZCS", "AC", postal(`^(?:((?:[A-HJ-NP-Z])?\d{4})([A-Z]{3})?)$`)},
	"AS": {"NOACSZ", "ACSZ", postal(`^(?:(96799)(?:[ \-](\d{4}))?)$`)},
	"AT": {"ONAZC", "ACZ", postal(`^(?:\d{4})$`)},
	"AU": {"ONACSZ", "ACSZ", postal(`^(?:\d{4})$`)},
	"AW": {"NOAC", "AC", nil},
	"AX": {"ONAZC", "ACZ", postal(`^(?:22\d{3})$`)},
	"AZ": {"NOAZC", "AC", postal(`^(?:\d{4})$`)},
	"BA": {"NOAZC", "AC", postal(`^(?:\d{5})$`)},
	"BB": {"NOACSZ", "AC", postal(`^(?:BB\d{5})$`)},
	"BD": {"NOACZ", "AC", postal(`^(?:\d{4})$`)},
	"BE": {"ONAZC", "ACZ", postal(`^(?:\d{4})$`)},
	"BF": {"NOAC", "AC", nil},
	"BG": {"NOAZC", "AC", postal(`^(?:\d{4})$`)},
	"BH": {"NOACZ", "AC", postal(`^(?:(?:^|\b)(?:1[0-2]|[1-9])\d{2}(?:$|\b))$`)},
	"BI": {"NOAC", "AC", nil},
	"BJ": {"NOAC", "AC", nil},
	"BL": {"ONAZC", "ACZ", postal(`^(?:9[78][01]\d{2})$`)},
	"BM": {"NOACZ", "AC", postal(`^(?:[A-Z]{2} ?[A-Z0-9]{2})$`)},
	"BN": {"NOACZ", "AC", postal(`^(?:[A-Z]{2} ?\d{4})$`)},
	"BO": {"NOAC", "AC", nil},
	"BQ": {"NOAC", "AC", nil},
	"BR": {"ONACSZ", "ASCZ", postal(`^(?:\d{5}-?\d{3})$`)},
	"BS": {"NOACS", "AC", nil},
	"BT": {"NOACZ", "AC", postal(`^(?:\d{5})$`)},
	"BV": {"NOAC", "AC", nil},
	"BW": {"NOAC", "AC", nil},
	"BY": {"ONAZCS", "AC", postal(`^(?:\d{6})$`)},
	"BZ": {"NOAC", "AC", nil},
	"CA": {"NOACSZ", "ACSZ", postal(`^(?:[ABCEGHJKLMNPRSTVXY]\d[ABCEGHJ-NPRSTV-Z] ?\d[ABCEGHJ-NPRSTV-Z]\d)$`)},
	"CC": {"ONACSZ", "AC", postal(`^(?:6799)$`)},
	"CD": {"NOAC", "AC", nil},
	"CF": {"NOAC", "AC", nil},
	"CG": {"NOAC", "AC", nil},
	"CH": {"ONAZC", "ACZ", postal(`^(?:\d{4})$`)},
	"CI": {"NOAC", "AC", nil},
	"CK": {"NOAC", "AC", nil},
	"CL": {"NOAZCS", "AC", postal(`^(?:\d{7})$`)},
	"CM": {"NOAC", "AC", nil},
	"CN": {"ZSCAON", "ACSZ", postal(`^(?:\d{6})$`)},
	"CO": {"NOACSZ", "AS", postal(`^(?:\d{6})$`)},
	"CR": {"NOASCZ", "ACS", postal(`^(?:\d{4,5}|\d{3}-\d{4})$`)},
	"CU": {"NOACSZ", "AC", postal(`^(?:\d{5})$`)},
	"CV": {"NOAZCS", "AC", postal(`^(?:\d{4})$`)},
	"CW": {"NOAC", "AC", nil},
	"CX": {"ONACSZ", "AC", postal(`^(?:6798)$`)},
	"CY": {"NOAZC", "AC", postal(`^(?:\d{4})$`)},
	"CZ": {"NOAZC", "ACZ", postal(`^(?:\d{3} ?\d{2})$`)},
	"DE": {"NOAZC", "ACZ", postal(`^(?:\d{5})$`)},
	"DJ": {"NOAC", "AC", nil},
	"DK": {"NOAZC", "ACZ", postal(`^(?:\d{4})$`)},
	"DM": {"NOAC", "AC", nil},
	"DO": {"NOAZC", "AC", postal(`^(?:\d{5})$`)},
	"DZ": {"NOAZC", "AC", postal(`^(?:\d{5})$`)},
	"EC": {"NOAZC", "AC", postal(`^(?:\d{6})$`)},
	"EE": {"NOAZCS", "ACZ", postal(`^(?:\d{5})$`)},
	"EG": {"NOACSZ", "AC", postal(`^(?:\d{5})$`)},
	"EH": {"NOAZC", "AC", postal(`^(?:\d{5})$`)},
	"ER": {"NOAC", "AC", nil},
	"ES": {"NOAZCS", "ACSZ", postal(`^(?:\d{5})$`)},
	"ET": {"NOAZC", "AC", postal(`^(?:\d{4})$`)},
	"FI": {"ONAZC", "ACZ", postal(`^(?:\d{5})$`)},
	"FJ": {"NOAC", "AC", nil},
	"FK": {"NOACZ", "ACZ", postal(`^(?:FIQQ 1ZZ)$`)},
	"FM": {"NOACSZ", "ACSZ", postal(`^(?:(9694[1-4])(?:[ \-](\d{4}))?)$`)},
	"FO": {"NOAZC", "AC", postal(`^(?:\d{3})$`)},
	"FR": {"ONAZC", "ACZ", postal(`^(?:\d{2} ?\d{3})$`)},
	"GA": {"NOAC", "AC", nil},
	"GB": {"NOACZ", "ACZ", postal(`^(?:GIR ?0AA|(?:(?:AB|AL|B|BA|BB|BD|BF|BH|BL|BN|BR|BS|BT|BX|CA|CB|CF|CH|CM|CO|CR|CT|CV|CW|DA|DD|DE|DG|DH|DL|DN|DT|DY|E|EC|EH|EN|EX|FK|FY|G|GL|GY|GU|HA|HD|HG|HP|HR|HS|HU|HX|IG|IM|IP|IV|JE|KA|KT|KW|KY|L|LA|LD|LE|LL|LN|LS|LU|M|ME|MK|ML|N|NE|NG|NN|NP|NR|NW|OL|OX|PA|PE|PH|PL|PO|PR|RG|RH|RM|S|SA|SE|SG|SK|SL|SM|SN|SO|SP|SR|SS|ST|SW|SY|TA|TD|TF|TN|TQ|TR|TS|TW|UB|W|WA|WC|WD|WF|WN|WR|WS|WV|YO|ZE)(?:\d[\dA-Z]? ?\d[ABD-HJLN-UW-Z]{2}))|BFPO ?\d{1,4})$`)},
	"GD": {"NOAC", "AC", nil},
	"GE": {"NOAZC", "AC", postal(`^(?:\d{4})$`)},
	"GF": {"ONAZC", "ACZ", postal(`^(?:9[78]3\d{2})$`)},
	"GG": {"NOACZ", "ACZ", postal(`^(?:GY\d[\dA-Z]? ?\d[ABD-HJLN-UW-Z]{2})$`)},
	"GH": {"NOAC", "AC", nil},
	"GI": {"NOAZ", "A", postal(`^(?:GX11 1AA)$`)},
	"GL": {"NOAZC", "ACZ", postal(`^(?:39\d{2})$`)},
	"GM": {"NOAC", "AC", nil},
	"GN": {"NOZAC", "AC", postal(`^(?:\d{3})$`)},
	"GP": {"ONAZC", "ACZ", postal(`^(?:9[78][01]\d{2})$`)},
	"GQ": {"NOAC", "AC", nil},
	"GR": {"NOAZC", "ACZ", postal(`^(?:\d{3} ?\d{2})$`)},
	"GS": {"NOACZ", "ACZ", postal(`^(?:SIQQ 1ZZ)$`)},
	"GT": {"NOAZC", "AC", postal(`^(?:\d{5})$`)},
	"GU": {"NOACZ", "ACZ", postal(`^(?:(969(?:[12]\d|3[12]))(?:[ \-](\d{4}))?)$`)},
	"GW": {"NOAZC", "AC", postal(`^(?:\d{4})$`)},
	"GY": {"NOAC", "AC", nil},
	"HK": {"SCAON", "AS", nil},
	"HM": {"ONACSZ", "AC", postal(`^(?:\d{4})$`)},
	"HN": {"NOACSZ", "ACS", postal(`^(?:\d{5})$`)},
	"HR": {"NOAZC", "AC", postal(`^(?:\d{5})$`)},
	"HT": {"NOAZC", "AC", postal(`^(?:\d{4})$`)},
	"HU": {"NOCAZ", "ACZ", postal(`^(?:\d{4})$`)},
	"ID": {"NOACSZ", "AS", postal(`^(?:\d{5})$`)},
	"IE": {"NOACSZ", "AC", postal(`^(?:[\dA-Z]{3} ?[\dA-Z]{4})$`)},
	"IL": {"NOACZ", "AC", postal(`^(?:\d{5}(?:\d{2})?)$`)},
	"IM": {"NOACZ", "ACZ", postal(`^(?:IM\d[\dA-Z]? ?\d[ABD-HJLN-UW-Z]{2})$`)},
	"IN": {"NOACZS", "ACSZ", postal(`^(?:\d{6})$`)},
	"IO": {"NOACZ", "ACZ", postal(`^(?:BBND 1ZZ)$`)},
	"IQ": {"ONACSZ", "ACS", postal(`^(?:\d{5})$`)},
	"IR": {"ONSCAZ", "AC", postal(`^(?:\d{5}-?\d{5})$`)},
	"IS": {"NOAZC", "AC", postal(`^(?:\d{3})$`)},
	"IT": {"NOAZCS", "ACSZ", postal(`^(?:\d{5})$`)},
	"JE": {"NOACZ", "ACZ", postal(`^(?:JE\d[\dA-Z]? ?\d[ABD-HJLN-UW-Z]{2})$`)},
	"JM": {"NOACS", "ACS", nil},
	"JO": {"NOACZ", "AC", postal(`^(?:\d{5})$`)},
	"JP": {"ZSAON", "ASZ", postal(`^(?:\d{3}-?\d{4})$`)},
	"KE": {"NOACZ", "AC", postal(`^(?:\d{5})$`)},
	"KG": {"NOAZC", "AC", postal(`^(?:\d{6})$`)},
	"KH": {"NOACZ", "AC", postal(`^(?:\d{5,6})$`)},
	"KI": {"NOASC", "AC", nil},
	"KM": {"NOAC", "AC", nil},
	"KN": {"NOACS", "ACS", nil},
	"KP": {"ZSCAON", "AC", nil},
	"KR": {"SCAONZ", "ACSZ", postal(`^(?:\d{5})$`)},
	"KW": {"NOAZC", "AC", postal(`^(?:\d{5})$`)},
	"KY": {"NOASZ", "AS", postal(`^(?:KY\d-\d{4})$`)},
	"KZ": {"ZSCAON", "AC", postal(`^(?:\d{6})$`)},
	"LA": {"NOAZC", "AC", postal(`^(?:\d{5})$`)},
	"LB": {"NOACZ", "AC", postal(`^(?:(?:\d{4})(?: ?(?:\d{4}))?)$`)},
	"LC": {"NOAC", "AC", nil},
	"LI": {"ONAZC", "ACZ", postal(`^(?:948[5-9]|949[0-8])$`)},
	"LK": {"NOACZ", "AC", postal(`^(?:\d{5})$`)},
	"LR": {"NOAZC", "AC", postal(`^(?:\d{4})$`)},
	"LS": {"NOACZ", "AC", postal(`^(?:\d{3})$`)},
	"LT": {"ONAZCS", "ACZ", postal(`^(?:\d{5})$`)},
	"LU": {"ONAZC", "ACZ", postal(`^(?:\d{4})$`)},
	"LV": {"NOASCZ", "ACZ", postal(`^(?:LV-\d{4})$`)},
	"LY": {"NOAC", "AC", nil},
	"MA": {"NOAZC", "AC", postal(`^(?:\d{5})$`)},
	"MC": {"NOAZC", "AC", postal(`^(?:980\d{2})$`)},
	"MD": {"NOAZC", "AC", postal(`^(?:\d{4})$`)},
	"ME": {"NOAZC", "AC", postal(`^(?:8\d{4})$`)},
	"MF": {"ONAZC", "ACZ", postal(`^(?:9[78][01]\d{2})$`)},
	"MG": {"NOAZC", "AC", postal(`^(?:\d{3})$`)},
	"MH": {"NOACSZ", "ACSZ", postal(`^(?:(969[67]\d)(?:[ \-](\d{4}))?)$`)},
	"MK": {"NOAZC", "AC", postal(`^(?:\d{4})$`)},
	"ML": {"NOAC", "AC", nil},
	"MM": {"NOACZ", "AC", postal(`^(?:\d{5})$`)},
	"MN": {"NOACSZ", "AC", postal(`^(?:\d{5})$`)},
	"MO": {"AON", "A", nil},
	"MP": {"NOACSZ", "ACSZ", postal(`^(?:(9695[012])(?:[ \-](\d{4}))?)$`)},
	"MQ": {"ONAZC", "ACZ", postal(`^(?:9[78]2\d{2})$`)},
	"MR": {"NOAC", "AC", nil},
	"MS": {"NOAC", "AC", nil},
	"MT": {"NOACZ", "AC", postal(`^(?:[A-Z]{3} ?\d{2,4})$`)},
	"MU": {"NOAZC", "AC", postal(`^(?:\d{3}(?:\d{2}|[A-Z]{2}\d{3}))$`)},
	"MV": {"NOACZ", "AC", postal(`^(?:\d{5})$`)},
	"MW": {"NOAC", "AC", nil},
	"MX": {"NOAZCS", "ACSZ", postal(`^(?:\d{5})$`)},
	"MY": {"NOAZCS", "ACZ", postal(`^(?:\d{5})$`)},
	"MZ": {"NOAZCS", "AC", postal(`^(?:\d{4})$`)},
	"NA": {"NOACZ", "AC", postal(`^(?:\d{5})$`)},
	"NC": {"ONAZC", "ACZ", postal(`^(?:988\d{2})$`)},
	"NE": {"NOAZC", "AC", postal(`^(?:\d{4})$`)},
	"NF": {"ONACSZ", "AC", postal(`^(?:2899)$`)},
	"NG": {"NOACZS", "AC", postal(`^(?:\d{6})$`)},
	"NI": {"NOAZCS", "AC", postal(`^(?:\d{5})$`)},
	"NL": {"ONAZC", "ACZ", postal(`^(?:[1-9]\d{3} ?(?:[A-RT-Z][A-Z]|S[BCE-RT-Z]))$`)},
	"NO": {"NOAZC", "ACZ", postal(`^(?:\d{4})$`)},
	"NP": {"NOACZ", "AC", postal(`^(?:\d{5})$`)},
	"NR": {"NOAS", "AS", nil},
	"NU": {"NOAC", "AC", nil},
	"NZ": {"NOACZ", "ACZ", postal(`^(?:\d{4})$`)},
	"OM": {"NOAZC", "AC", postal(`^(?:(?:PC )?\d{3})$`)},
	"PA": {"NOACS", "AC", nil},
	"PE": {"NOACZS", "AC", postal(`^(?:(?:LIMA \d{1,2}|CALLAO 0?\d)|[0-2]\d{4})$`)},
	"PF": {"NOAZCS", "ACSZ", postal(`^(?:987\d{2})$`)},
	"PG": {"NOACZS", "ACS", postal(`^(?:\d{3})$`)},
	"PH": {"NOACZS", "AC", postal(`^(?:\d{4})$`)},
	"PK": {"NOACZ", "AC", postal(`^(?:\d{5})$`)},
	"PL": {"NOAZC", "ACZ", postal(`^(?:\d{2}-\d{3})$`)},
	"PM": {"ONAZC", "ACZ", postal(`^(?:9[78]5\d{2})$`)},
	"PN": {"NOACZ", "ACZ", postal(`^(?:PCRN 1ZZ)$`)},
	"PR": {"NOACZ", "ACZ", postal(`^(?:(00[679]\d{2})(?:[ \-](\d{4}))?)$`)},
	"PS": {"NOAC", "AC", nil},
	"PT": {"NOAZC", "ACZ", postal(`^(?:\d{4}-\d{3})$`)},
	"PW": {"NOACSZ", "ACSZ", postal(`^(?:(969(?:39|40))(?:[ \-](\d{4}))?)$`)},
	"PY": {"NOAZC", "AC", postal(`^(?:\d{4})$`)},
	"QA": {"NOAC", "AC", nil},
	"RE": {"ONAZC", "ACZ", postal(`^(?:9[78]4\d{2})$`)},
	"RO": {"NOAZSC", "ACZ", postal(`^(?:\d{6})$`)},
	"RS": {"NOAZC", "AC", postal(`^(?:\d{5,6})$`)},
	"RU": {"NOACSZ", "ACSZ", postal(`^(?:\d{6})$`)},
	"RW": {"NOAC", "AC", nil},
	"SA": {"NOACZ", "AC", postal(`^(?:\d{5})$`)},
	"SB": {"NOAC", "AC", nil},
	"SC": {"NOACS", "AC", nil},
	"SD": {"NOACZ", "AC", postal(`^(?:\d{5})$`)},
	"SE": {"ONAZC", "ACZ", postal(`^(?:\d{3} ?\d{2})$`)},
	"SG": {"NOAZ", "AZ", postal(`^(?:\d{6})$`)},
	"SH": {"NOACZ", "ACZ", postal(`^(?:(?:ASCN|STHL) 1ZZ)$`)},
	"SI": {"NOAZC", "AC", postal(`^(?:\d{4})$`)},
	"SJ": {"NOAZC", "ACZ", postal(`^(?:\d{4})$`)},
	"SK": {"NOAZC", "ACZ", postal(`^(?:\d{3} ?\d{2})$`)},
	"SL": {"NOAC", "AC", nil},
	"SM": {"NOAZC", "AZ", postal(`^(?:4789\d)$`)},
	"SN": {"NOAZC", "AC", postal(`^(?:\d{5})$`)},
	"SO": {"NOACSZ", "ACS", postal(`^(?:[A-Z]{2} ?\d{5})$`)},
	"SR": {"NOACS", "AC", nil},
	"SS": {"NOAC", "AC", nil},
	"ST": {"NOAC", "AC", nil},
	"SV": {"NOAZCS", "ACS", postal(`^(?:CP [1-3][1-7][0-2]\d)$`)},
	"SX": {"NOAC", "AC", nil},
	"SY": {"NOAC", "AC", nil},
	"SZ": {"NOACZ", "AC", postal(`^(?:[HLMS]\d{3})$`)},
	"TA": {"NOACZ", "AC", postal(`^(?:TDCU 1ZZ)$`)},
	"TC": {"NOACZ", "ACZ", postal(`^(?:TKCA 1ZZ)$`)},
	"TD": {"NOAC", "AC", nil},
	"TF": {"NOAC", "AC", nil},
	"TG": {"NOAC", "AC", nil},
	"TH": {"NOACSZ", "AC", postal(`^(?:\d{5})$`)},
	"TJ": {"NOAZC", "AC", postal(`^(?:\d{6})$`)},
	"TK": {"NOAC", "AC", nil},
	"TL": {"NOAC", "AC", nil},
	"TM": {"NOAZC", "AC", postal(`^(?:\d{6})$`)},
	"TN": {"NOAZC", "AC", postal(`^(?:\d{4})$`)},
	"TO": {"NOAC", "AC", nil},
	"TR": {"NOAZCS", "ACZ", postal(`^(?:\d{5})$`)},
	"TT": {"NOAC", "AC", nil},
	"TV": {"NOACS", "AC", nil},
	"TW": {"ZSCAON", "ACSZ", postal(`^(?:\d{3}(?:\d{2,3})?)$`)},
	"TZ": {"NOAZC", "AC", postal(`^(?:\d{4,5})$`)},
	"UA": {"NOACSZ", "ACZ", postal(`^(?:\d{5})$`)},
	"UG": {"NOAC", "AC", nil},
	"UM": {"NOACSZ", "ACS", postal(`^(?:96898)$`)},
	"US": {"NOACSZ", "ACSZ", postal(`^(?:(\d{5})(?:[ \-](\d{4}))?)$`)},
	"UY": {"NOAZCS", "AC", postal(`^(?:\d{5})$`)},
	"UZ": {"NOAZCS", "AC", postal(`^(?:\d{6})$`)},
	"VA": {"NOAZC", "AC", postal(`^(?:00120)$`)},
	"VC": {"NOACZ", "AC", postal(`^(?:VC\d{4})$`)},
	"VE": {"NOACZS", "ACS", postal(`^(?:\d{4})$`)},
	"VG": {"NOACZ", "A", postal(`^(?:VG\d{4})$`)},
	"VI": {"NOACSZ", "ACSZ", postal(`^(?:(008(?:(?:[0-4]\d)|(?:5[01])))(?:[ \-](\d{4}))?)$`)},
	"VN": {"NOACSZ", "AC", postal(`^(?:\d{5}\d?)$`)},
	"VU": {"NOAC", "AC", nil},
	"WF": {"ONAZC", "ACZ", postal(`^(?:986\d{2})$`)},
	"WS": {"NOAC", "AC", nil},
	"XK": {"NOAZC", "AC", postal(`^(?:[1-7]\d{4})$`)},
	"YE": {"NOAC", "AC", nil},
	"YT": {"ONAZC", "ACZ", postal(`^(?:976\d{2})$`)},
	"ZA": {"NOACZ", "ACZ", postal(`^(?:\d{4})$`)},
	"ZM": {"NOAZC", "AC", postal(`^(?:\d{5})$`)},
	"ZW": {"NOAC", "AC", nil},
	"ZZ": {"NOAC", "AC", nil},
}

func countryAddressPolicy(country string) addressPolicy {
	if p, ok := addressPolicies[country]; ok {
		return p
	}
	return addressPolicy{layout: "NOAC", required: "AC"}
}

func localeFields(country string) map[string]storeapi.LocaleRule {
	p := countryAddressPolicy(country)
	rules := map[string]storeapi.LocaleRule{}
	for _, f := range []struct {
		key, token string
		offset     int
	}{
		{"first_name", "N", 0}, {"last_name", "N", 1}, {"company", "O", 0}, {"address_1", "A", 0}, {"address_2", "A", 1}, {"city", "C", 0}, {"state", "S", 0}, {"postcode", "Z", 0},
	} {
		pos := strings.Index(p.layout, f.token)
		// Recipient and street lines remain available for identity and delivery.
		hidden := pos < 0 && f.token != "N" && f.token != "A"
		index := 10*(pos+2) + f.offset
		required := f.token == "N" || f.key == "address_1" || (f.key != "address_2" && strings.Contains(p.required, f.token))
		if f.token == "Z" {
			required = !hidden
		}
		r := storeapi.LocaleRule{Index: &index, Required: &required, Hidden: &hidden}
		if f.token == "Z" && p.postal != nil {
			r.Pattern = p.postal.source
		}
		rules[f.key] = r
	}
	return rules
}
