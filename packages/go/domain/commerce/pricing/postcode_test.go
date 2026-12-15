package pricing

import "testing"

func checkPostcode(t *testing.T, release, country, input, rule string, want bool) {
	t.Helper()
	p, err := newTaxPostcode(release, country, input)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := p.matches(rule); err != nil || got != want {
		t.Errorf("%s %s %q vs %q: got %t, %v; want %t", release, country, input, rule, got, err, want)
	}
}

func TestTaxPostcodeUsesFormattedPrefixesButBothExactForms(t *testing.T) {
	for _, release := range []string{"11.2.1", "11.3.1"} {
		for _, tc := range []struct {
			code string
			want bool
		}{{"K1A0B1", true}, {"K1A 0B1", true}, {"K1A 0B1*", true}, {"K1A *", true}, {"K1A 0*", true}, {"K1A0*", false}, {"K1A0B2", false}, {"*", true}} {
			checkPostcode(t, release, "CA", " k1a-0b1 ", tc.code, tc.want)
		}
	}
}

func TestTaxPostcodeZIPPlusFourByRelease(t *testing.T) {
	for _, release := range []string{"11.2.1", "11.3.1"} {
		for _, country := range []string{"US", "PR", "MN"} {
			checkPostcode(t, release, country, "01234-5678", "01234", release == "11.3.1")
			checkPostcode(t, release, country, "01234-5678", "01234*", true)
			checkPostcode(t, release, country, "01234-5678", "01235", false)
			checkPostcode(t, release, country, "0123456780", "01234", false)
		}
		checkPostcode(t, release, "CA", "01234-5678", "01234", false)
	}
}

func TestTaxPostcodeRangesUseInclusiveNumericOrEncodedBounds(t *testing.T) {
	for _, release := range []string{"11.2.1", "11.3.1"} {
		for _, tc := range []struct {
			input, rule string
			want        bool
		}{
			{"00099", "99...101", true}, {"00100", "99...101", true},
			{"00101", "99...101", true}, {"00102", "99...101", false},
			{"01234-5678", "01233...00001234", release == "11.3.1"}, // bound value, not string length
			{"01235-5678", "01233...01234", false},
			{"01234-5678", "12345677...12345678", true}, // full ZIP+4, leading zero omitted
			{"00021-0001", "00000...100000", false},     // upper bound >= 100000: compare full postcode
		} {
			checkPostcode(t, release, "US", tc.input, tc.rule, tc.want)
		}
		// wc_make_numeric_postcode maps A and 1 to 01, B to 02.
		// Short bounds are padded on the RIGHT with zeros, including the maximum.
		for _, tc := range []struct {
			input, rule string
			want        bool
		}{
			{"A0", "A...B", true}, {"A1", "A...B", true}, {"B0", "A...B", true}, {"B1", "A...B", false},
			{"10", "A0...A0", true}, {"K1A 0B1", "K1A 0B0 ... K1A 0B2", true},
		} {
			checkPostcode(t, release, "CA", tc.input, tc.rule, tc.want)
		}
	}
}

func TestTaxPostcodePreservesCaseOfCountryArgument(t *testing.T) {
	// WC's SQL uppercases country, but wc_format_postcode's switch and
	// get_zip_code_from_zip_plus_four's country allowlist use the raw value.
	checkPostcode(t, "11.3.1", "us", "10001-2345", "10001", false)
	checkPostcode(t, "11.3.1", "us", "10001-2345", "100012*", true)
}

func TestTaxPostcodeRejectsUnverifiedSemantics(t *testing.T) {
	for _, tc := range []struct{ release, country, input string }{
		{"11.3.2", "US", "10001"}, {"11.3.1", "XX", "10001"},
		{"11.3.1", "Uſ", "10001"}, // Unicode uppercasing must not manufacture an ISO code
		{"11.3.1", "US", "É1"}, {"11.3.1", "US", "%31"},
	} {
		if _, err := newTaxPostcode(tc.release, tc.country, tc.input); err == nil {
			t.Errorf("unexpected support for %+v", tc)
		}
	}
	p, err := newTaxPostcode("11.3.1", "US", "10001")
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range []string{"", "É*", "ab*", "10*01", "1..3", "1...2...3", "...9", "1E2...9E2", "-1...10", "0...99999999999999999999", "A...ABCDEFGHIJ"} {
		if ok, err := p.matches(rule); ok || err == nil {
			t.Errorf("expected unsupported rule %q, got %t, %v", rule, ok, err)
		}
	}
}
