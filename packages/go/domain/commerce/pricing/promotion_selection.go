package pricing

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
)

// PromotionCandidate is a rule already evaluated for this cart. BenefitMinor is
// its realizable saving in the cart's currency and precision, not face value.
// Method is "code" only for a valid code entered by the buyer. Class is the
// derived combination class; nil Combinations is legacy, not explicit [].
type PromotionCandidate struct {
	ID                      int64
	Method, Class, Currency string
	Eligible                bool
	BenefitMinor            int64
	Priority                int
	Combinations            []string
}

var promotionCurrency = regexp.MustCompile(`^[A-Z]{3}$`)

func promotionClass(class string) bool {
	return class == "product" || class == "order" || class == "shipping"
}

// SelectPromotions returns compatible rule IDs, not additive discounts or line
// allocations. Supply confirmed eligible, positive-benefit candidates from one
// cart evaluation, with manual codes in entry order. A nil slice denotes an
// unresolved candidate set; an explicit empty slice denotes no candidates.
// Any unsupported candidate (including legacy combination policy) fails the
// whole selection; do not discard it and quote the remaining offers.
func SelectPromotions(currency string, candidates []PromotionCandidate) ([]int64, error) {
	if candidates == nil || !promotionCurrency.MatchString(currency) {
		return nil, errors.New("unresolved cart currency or promotion candidates")
	}
	seen := make(map[int64]bool, len(candidates))
	for _, c := range candidates {
		if c.ID < 1 || seen[c.ID] || (c.Method != "code" && c.Method != "automatic") || c.Priority < 0 || c.Priority > 1000 {
			return nil, fmt.Errorf("invalid promotion identity, method or priority for %d", c.ID)
		}
		seen[c.ID] = true
		if !c.Eligible || c.Currency != currency || c.BenefitMinor <= 0 {
			return nil, fmt.Errorf("promotion %d lacks confirmed eligibility or a realizable cart benefit", c.ID)
		}
		if !promotionClass(c.Class) || c.Combinations == nil {
			return nil, fmt.Errorf("promotion %d lacks explicit combination policy", c.ID)
		}
		for _, class := range c.Combinations {
			if !promotionClass(class) {
				return nil, fmt.Errorf("unknown combination class for promotion %d", c.ID)
			}
		}
	}

	ordered := slices.Clone(candidates)
	slices.SortStableFunc(ordered, func(a, b PromotionCandidate) int {
		if a.Method != b.Method {
			if a.Method == "code" {
				return -1
			}
			return 1
		}
		if a.Method == "code" {
			return 0 // keep the buyer's entry order
		}
		return cmp.Or(cmp.Compare(b.Priority, a.Priority), cmp.Compare(b.BenefitMinor, a.BenefitMinor), cmp.Compare(a.ID, b.ID))
	})
	selected := ordered[:0]
	ids := make([]int64, 0, len(ordered))
next:
	for _, c := range ordered {
		for _, prior := range selected {
			if !slices.Contains(c.Combinations, prior.Class) || !slices.Contains(prior.Combinations, c.Class) {
				continue next
			}
		}
		selected = append(selected, c)
		ids = append(ids, c.ID)
	}
	return ids, nil
}
