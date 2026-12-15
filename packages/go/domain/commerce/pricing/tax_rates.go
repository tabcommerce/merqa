package pricing

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strings"
	"unicode"
)

type TaxAddress struct{ Country, State, City, Postcode string }

// TaxRule is a native Woo rule, not a shopper-provided rate. Class is Woo's
// stored slug. Duplicate location rows count separately in the native join.
type TaxRule struct {
	Rate                  NativeRate
	Class, Country, State string
	Priority              int
	Shipping              bool
	Postcodes, Cities     []string
}

// MatchNativeTaxRates receives one published source's complete rate table.
// Its class argument is the resolved product (or shipping) tax class slug.
func MatchNativeTaxRates(release string, addr TaxAddress, class string, rules []TaxRule, shipping bool) ([]NativeRate, error) {
	if rules == nil {
		return nil, errors.New("native tax rules unavailable")
	}
	if addr.Country == "" {
		return []NativeRate{}, nil
	}
	if release != "11.2.1" && release != "11.3.1" {
		return nil, errors.New("unsupported native tax release")
	}
	var postcode *taxPostcode
	type winner struct {
		rule  TaxRule
		count int
	}
	winners := map[int]winner{}
	for _, r := range rules {
		if r.Class != class || r.Country != "" && !strings.EqualFold(r.Country, addr.Country) || r.State != "" && !strings.EqualFold(r.State, addr.State) {
			continue
		}
		if r.Rate.ID <= 0 || r.Rate.PercentE4 < 0 || r.Rate.PercentE4 > micro || r.Priority < 1 {
			return nil, errors.New("invalid native tax rule")
		}
		var postal, cities int
		if len(r.Postcodes) != 0 && postcode == nil {
			p, err := newTaxPostcode(release, addr.Country, addr.Postcode)
			if err != nil {
				return nil, err
			}
			postcode = &p
		}
		for _, code := range r.Postcodes {
			ok, err := postcode.matches(code)
			if err != nil {
				return nil, err
			}
			if ok {
				postal++
			}
		}
		if len(r.Postcodes) != 0 && postal == 0 {
			continue
		}
		for _, city := range r.Cities {
			// The source MySQL collation is not mirrored. Do not guess an
			// accent-insensitive match when either operand needs it.
			if strings.IndexFunc(city, nonASCII) >= 0 || strings.IndexFunc(addr.City, nonASCII) >= 0 {
				return nil, errors.New("native city collation unavailable")
			}
			if strings.EqualFold(city, addr.City) {
				cities++
			}
		}
		if len(r.Cities) != 0 && cities == 0 {
			continue
		}
		// WC_Tax joins the locations table twice on rate ID, not on
		// location type. With just one dimension, each matching row joins
		// every row; with both, only matching postcode × city pairs survive.
		count := postal * cities
		if len(r.Cities) == 0 {
			count = postal * len(r.Postcodes)
		} else if len(r.Postcodes) == 0 {
			count = cities * len(r.Cities)
		}
		w, exists := winners[r.Priority]
		// At this point both nonempty countries (or states) match the same
		// address. Nonempty wins, then larger join count, then smaller ID.
		if !exists || cmp.Or(cmp.Compare(len(r.Country), len(w.rule.Country)), cmp.Compare(len(r.State), len(w.rule.State)), cmp.Compare(count, w.count), cmp.Compare(w.rule.Rate.ID, r.Rate.ID)) > 0 {
			winners[r.Priority] = winner{r, count}
		}
	}
	out := make([]NativeRate, 0, len(winners))
	for _, priority := range slices.Sorted(maps.Keys(winners)) {
		r := winners[priority].rule
		if !shipping || r.Shipping {
			out = append(out, r.Rate)
		}
	}
	return out, nil
}

func nonASCII(r rune) bool { return r > unicode.MaxASCII }
