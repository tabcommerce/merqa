package pricing

import (
	"reflect"
	"testing"
)

func TestCatalogStackUsesParentMembershipAndConcretePrice(t *testing.T) {
	source := CatalogMarket{Currency: "CAD", Rate: "3", Decimals: 2}
	tiers := []CatalogTier{{MinimumQuantity: 3, Price: "1.00"}}
	markets := map[string]CatalogStackMarket{"ca": {Direct: &AssignedCatalog{
		ID: "north", Source: source, AdjustmentPercent: "-5", Selection: "selected",
		ProductIDs: []int64{10}, ExcludedVariants: map[int64][]int64{10: {12}, 20: {11}},
		Prices: map[int64]CatalogItemPrice{10: {FixedPrice: "9.99"}, 11: {FixedPrice: "2.00", Tiers: tiers}},
	}}}
	for _, tc := range []struct {
		name             string
		product, variant int64
		included         bool
		price            string
		tiers            []CatalogTier
	}{
		{"listed product", 10, 0, true, "9.99", nil},
		{"included variant only reads own record", 10, 11, true, "2.00", tiers},
		{"excluded sibling", 10, 12, false, "", nil},
		{"no parent price fallback", 10, 13, true, "", nil},
		{"listed concrete ID does not include its unlisted parent", 20, 10, false, "9.99", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stack, err := ResolveCatalogStack(markets, "ca", tc.product, tc.variant)
			want := []CatalogCandidate{{ID: "north", Included: tc.included, Source: source, FixedPrice: tc.price, AdjustmentPercent: "-5", Tiers: tc.tiers}}
			if err != nil || !reflect.DeepEqual(stack, want) {
				t.Fatalf("got %+v, %v; want %+v", stack, err, want)
			}
		})
	}
}

func TestCatalogStackFollowsCurrentAssignmentsAndParents(t *testing.T) {
	child := &AssignedCatalog{ID: "city", Selection: "all", ProductIDs: []int64{10}}
	regional := &AssignedCatalog{ID: "region", Selection: "selected", ProductIDs: []int64{10}}
	markets := map[string]CatalogStackMarket{
		"city":    {ParentID: "country", Direct: child},
		"country": {ParentID: "region", InheritCatalogs: true, Direct: &AssignedCatalog{ID: "dormant", Selection: "all"}},
		"region":  {ParentID: "default", Direct: regional},
		"default": {},
	}
	check := func(product int64, want []CatalogCandidate) {
		t.Helper()
		stack, err := ResolveCatalogStack(markets, "city", product, 0)
		if err != nil || !reflect.DeepEqual(stack, want) {
			t.Fatalf("got %+v, %v; want %+v", stack, err, want)
		}
	}
	check(10, []CatalogCandidate{{ID: "city"}, {ID: "region", Included: true}})
	check(11, []CatalogCandidate{{ID: "city", Included: true}, {ID: "region"}})
	markets["city"] = CatalogStackMarket{ParentID: "country", InheritCatalogs: true, Direct: child}
	check(10, []CatalogCandidate{{ID: "region", Included: true}})
	markets["other"] = CatalogStackMarket{Direct: &AssignedCatalog{ID: "new", Selection: "all"}}
	markets["country"] = CatalogStackMarket{ParentID: "other"}
	check(10, []CatalogCandidate{{ID: "new", Included: true}})
	markets["country"] = CatalogStackMarket{}
	check(10, []CatalogCandidate{}) // known end; nothing custom on the new chain
}

func TestCatalogStackRejectsUnresolvedLineage(t *testing.T) {
	for _, tc := range []struct{ name, market, parent string }{
		{"unknown market", "absent", ""},
		{"missing ancestor", "child", "absent"},
		{"cycle", "child", "child"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			markets := map[string]CatalogStackMarket{
				"child":    {ParentID: "ancestor", Direct: &AssignedCatalog{ID: "local", Selection: "all"}},
				"ancestor": {ParentID: tc.parent},
			}
			got, err := ResolveCatalogStack(markets, tc.market, 10, 0)
			if got != nil || err == nil {
				t.Fatalf("unresolved lineage yielded %+v, %v", got, err)
			}
		})
	}
}

func TestCatalogStackNeedsProductIdentityEvenWithoutRestrictions(t *testing.T) {
	markets := map[string]CatalogStackMarket{"default": {}}
	for _, item := range [][2]int64{{0, 11}, {10, -1}} {
		got, err := ResolveCatalogStack(markets, "default", item[0], item[1])
		if got != nil || err == nil {
			t.Fatalf("invalid product/variant IDs %v yielded %+v, %v", item, got, err)
		}
	}
}
