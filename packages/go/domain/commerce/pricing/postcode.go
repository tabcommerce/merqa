package pricing

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// WC_Tax::find_rates uses wc_get_wildcard_postcodes, not a general glob.
// Limit comparison to core (no PHP filters), canonical ASCII mirror rows and
// the country formatters below. An error must not be treated as a non-match.
// Sources: plugins/woocommerce/includes/{wc-core,wc-formatting}-functions.php
// at WooCommerce 67e007c (11.2.1) and 89153b6 (11.3.1).
type taxPostcode struct {
	normal, formatted, zip5 string
}

var errTaxPostcode = errors.New("unsupported tax postcode semantics")

func newTaxPostcode(release, country, postcode string) (taxPostcode, error) {
	if release != "11.2.1" && release != "11.3.1" {
		return taxPostcode{}, errTaxPostcode
	}
	if len(country) != 2 {
		return taxPostcode{}, errTaxPostcode
	}
	switch strings.ToUpper(country) {
	case "US", "PR", "MN", "GB", "CA", "DE":
	default:
		return taxPostcode{}, errTaxPostcode
	}
	var normal strings.Builder
	for i := 0; i < len(postcode); i++ {
		c := postcode[i]
		switch {
		case c >= '0' && c <= '9' || c >= 'A' && c <= 'Z':
			normal.WriteByte(c)
		case c >= 'a' && c <= 'z':
			normal.WriteByte(c - 'a' + 'A')
		case c == ' ' || c == '-': // wc_normalize_postcode
		default:
			return taxPostcode{}, errTaxPostcode
		}
	}
	s := normal.String()
	p := taxPostcode{normal: s, formatted: s}
	// wc_format_postcode uses the exact country string, not the uppercased
	// value from WC_Tax's separate country predicate.
	switch country {
	case "GB", "CA":
		i := max(0, len(s)-3)
		p.formatted = strings.TrimSpace(s[:i] + " " + s[i:])
	case "US", "PR", "MN":
		if len(s) > 5 {
			p.formatted = s[:5] + "-" + s[5:]
		}
		if release == "11.3.1" && len(s) == 9 && strings.Trim(s, "0123456789") == "" {
			p.zip5 = s[:5]
		}
	}
	return p, nil
}

func (p taxPostcode) matches(code string) (bool, error) {
	if lo, hi, ok := strings.Cut(code, "..."); ok {
		return p.matchesRange(strings.Trim(lo, " "), strings.Trim(hi, " "))
	}
	literal, wildcard := strings.CutSuffix(code, "*")
	if code == "" || strings.TrimSpace(code) != code || strings.Trim(literal, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 -") != "" {
		return false, errTaxPostcode
	}
	if wildcard {
		return strings.HasPrefix(p.formatted, literal), nil
	}
	return code == p.normal || code == p.formatted || code == p.zip5, nil
}

var postcodeBound = regexp.MustCompile(`^[A-Z0-9]+([ -][A-Z0-9]+)*$`)
var postcodeExponent = regexp.MustCompile(`^[0-9]+E-?[0-9]+$`)

func (p taxPostcode) matchesRange(lo, hi string) (bool, error) {
	if !postcodeBound.MatchString(lo) || !postcodeBound.MatchString(hi) || postcodeExponent.MatchString(lo) || postcodeExponent.MatchString(hi) {
		// Do not emulate PHP float coercion (including scientific notation).
		return false, errTaxPostcode
	}
	if strings.Trim(lo, "0123456789") == "" && strings.Trim(hi, "0123456789") == "" {
		minVal, errMin := strconv.ParseUint(lo, 10, 63)
		maxVal, errMax := strconv.ParseUint(hi, 10, 63)
		s := p.normal
		if p.zip5 != "" && maxVal < 100000 {
			s = p.zip5
		}
		value, err := strconv.ParseUint(s, 10, 63)
		if err != nil || errMin != nil || errMax != nil {
			return false, errTaxPostcode
		}
		return minVal <= value && value <= maxVal, nil
	}
	// wc_make_numeric_postcode emits two digits per character. str_pad pads
	// each bound to the input's encoded length, not the longest bound.
	value, ok := encodedPostcode(p.normal, 0)
	minVal, okMin := encodedPostcode(lo, len(p.normal))
	maxVal, okMax := encodedPostcode(hi, len(p.normal))
	if !ok || !okMin || !okMax {
		return false, errTaxPostcode
	}
	return minVal <= value && value <= maxVal, nil
}

func encodedPostcode(s string, minChars int) (uint64, bool) {
	var value uint64
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '-' {
			continue
		}
		if n == 9 { // up to 18 decimal digits: exact on supported 64-bit PHP
			return 0, false
		}
		if c >= 'A' {
			value = value*100 + uint64(c-'A'+1)
		} else {
			value = value*100 + uint64(c-'0')
		}
		n++
	}
	if n == 0 || minChars > 9 {
		return 0, false
	}
	for ; n < minChars; n++ {
		value *= 100
	}
	return value, true
}
