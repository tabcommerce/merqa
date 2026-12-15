package pricing

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
)

func basicAction(kind string) bool {
	switch kind {
	case "free_shipping", "fixed", "percent", "fixed_per_item":
		return true
	}
	return false
}

func (r DiscountRule) cartAction() CartAction {
	a := r.Definition.definition.Action
	return CartAction{ID: r.ID, Revision: r.Revision, Priority: r.Priority, CapMinor: r.CapMinor, Kind: a.Kind, AmountMinor: a.AmountMinor, BasisPoints: a.BasisPoints,
		Variants: a.Variants, Components: a.Components, Steps: a.Steps, Zones: a.Zones, Methods: a.Methods, Basis: a.Basis, Buy: a.Buy, Get: a.Get, GiftVariant: a.GiftVariant, MaxUses: a.MaxUses, Threshold: a.Threshold}
}

// Check each kind's accepted parameters on both native writes and JSONB reads.
func (a Action) validate(version int) error {
	if !basicAction(a.Kind) && version != 2 {
		return invalidField("/action/kind")
	}
	expected := Action{Kind: a.Kind}
	if !basicAction(a.Kind) && a.Kind != "shipping_offer" {
		if i := slices.IndexFunc(a.Variants, func(v int64) bool { return v < 1 }); i >= 0 {
			return invalidField("/action/variants/" + strconv.Itoa(i))
		}
		expected.Variants = a.Variants
	}
	switch a.Kind {
	case "fixed", "fixed_per_item":
		if a.AmountMinor <= 0 {
			return invalidField("/action/amount_minor")
		}
		expected.AmountMinor = a.AmountMinor
	case "percent":
		if a.BasisPoints < 1 || a.BasisPoints > 10000 {
			return invalidField("/action/basis_points")
		}
		expected.BasisPoints = a.BasisPoints
	case "free_shipping":
	case "bundle":
		if len(a.Components) == 0 {
			return invalidField("/action/components")
		}
		if a.AmountMinor < 0 || a.AmountMinor > maxPromotionMinor {
			return invalidField("/action/amount_minor")
		}
		seen := map[int64]bool{}
		for i, c := range a.Components {
			if c.Quantity < 1 {
				return invalidField("/action/components/" + strconv.Itoa(i) + "/quantity")
			}
			if c.Variant < 1 || seen[c.Variant] {
				return invalidField("/action/components/" + strconv.Itoa(i) + "/variant")
			}
			seen[c.Variant] = true
		}
		expected.AmountMinor = a.AmountMinor
		expected.Components = a.Components
	case "tiered":
		if len(a.Steps) == 0 {
			return invalidField("/action/steps")
		}
		var prior int64
		for i, s := range a.Steps {
			if s.Minimum <= prior {
				return invalidField("/action/steps/" + strconv.Itoa(i) + "/minimum")
			}
			if s.Amount < 0 || s.Amount > maxPromotionMinor {
				return invalidField("/action/steps/" + strconv.Itoa(i) + "/amount")
			}
			prior = s.Minimum
		}
		expected.Steps = a.Steps
	case "spend_get":
		if a.Threshold <= 0 {
			return invalidField("/action/threshold")
		}
		if a.Basis != "before" && a.Basis != "after" {
			return invalidField("/action/basis")
		}
		expected.Basis = a.Basis
		expected.Threshold = a.Threshold
		if a.GiftVariant > 0 && a.Get > 0 && a.Get <= 1_000_000 {
			expected.GiftVariant = a.GiftVariant
			expected.Get = a.Get
		} else if a.AmountMinor > 0 {
			expected.AmountMinor = a.AmountMinor
		} else {
			if a.GiftVariant != 0 {
				if a.GiftVariant < 1 {
					return invalidField("/action/gift_variant")
				}
				return invalidField("/action/get")
			}
			return invalidField("/action/amount_minor")
		}
	case "gift_loop", "buy_get":
		if a.Buy < 1 || a.Buy > 1_000_000 {
			return invalidField("/action/buy")
		}
		if a.Get < 1 || a.Get > 1_000_000 {
			return invalidField("/action/get")
		}
		if a.MaxUses < 0 {
			return invalidField("/action/max_uses")
		}
		expected.Buy = a.Buy
		expected.Get = a.Get
		expected.MaxUses = a.MaxUses
		if a.Kind == "gift_loop" {
			if a.GiftVariant < 1 {
				return invalidField("/action/gift_variant")
			}
			expected.GiftVariant = a.GiftVariant
		} else {
			if a.BasisPoints < 1 || a.BasisPoints > 10000 {
				return invalidField("/action/basis_points")
			}
			expected.BasisPoints = a.BasisPoints
		}
	case "shipping_offer":
		invalid := func(x string) bool { return strings.TrimSpace(x) != x || x == "" }
		if len(a.Zones) == 0 {
			return invalidField("/action/zones")
		}
		if len(a.Methods) == 0 {
			return invalidField("/action/methods")
		}
		if i := slices.IndexFunc(a.Zones, invalid); i >= 0 {
			return invalidField("/action/zones/" + strconv.Itoa(i))
		}
		if i := slices.IndexFunc(a.Methods, invalid); i >= 0 {
			return invalidField("/action/methods/" + strconv.Itoa(i))
		}
		expected.Zones = a.Zones
		expected.Methods = a.Methods
	default:
		return invalidField("/action/kind")
	}
	if !reflect.DeepEqual(expected, a) {
		want, got := reflect.ValueOf(expected), reflect.ValueOf(a)
		for i := 0; i < got.NumField(); i++ {
			if !reflect.DeepEqual(want.Field(i).Interface(), got.Field(i).Interface()) {
				name, _, _ := strings.Cut(got.Type().Field(i).Tag.Get("json"), ",")
				return invalidField("/action/" + name)
			}
		}
	}
	return nil
}
