package pricing

import (
	"cmp"
	"slices"
)

// PromotionProgress is the only promotion hint safe for a bound private cart.
type PromotionProgress struct {
	Title        string `json:"title"`
	Kind         string `json:"kind"`
	Basis        string `json:"basis"`
	Remaining    int64  `json:"remaining"`
	BenefitMinor int64  `json:"benefit_minor"`
}

type promotionHint struct {
	id       int64
	priority int
	room     int64
	progress PromotionProgress
}

// Reserve enough for every potentially active competing rule, even those
// that are below threshold today. With an unbounded or incompatible peer the
// next basket cannot be proved from this one. Do not speculate by adding a
// fictitious line with an invented price, membership or tax class.
func redeemableHints(hints []promotionHint, active map[int64]PromotionRule) []PromotionProgress {
	slices.SortFunc(hints, func(a, b promotionHint) int {
		return cmp.Or(cmp.Compare(b.priority, a.priority), cmp.Compare(b.progress.BenefitMinor, a.progress.BenefitMinor), cmp.Compare(a.id, b.id))
	})
	out := []PromotionProgress{}
next:
	for _, h := range hints {
		room := h.room
		for id, r := range active {
			if id == h.id {
				continue
			}
			if r.Kind != "fixed_cart" || r.Repeat || !slices.Contains(active[h.id].Combinations, "order") || !slices.Contains(r.Combinations, "order") {
				continue next
			}
			bound := r.Amount
			for _, s := range r.Steps {
				bound = max(bound, s.Amount)
			}
			room -= bound
			if room < h.progress.BenefitMinor {
				continue next
			}
		}
		out = append(out, h.progress)
		if len(out) == 3 {
			break
		}
	}
	return out
}
