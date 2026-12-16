package catalogstock

import (
	"slices"
	"testing"

	"tabcommerce.io/domain/commerce/pricing"
)

func TestListingFilterMatchesCatalogStack(t *testing.T) {
	catalogs := []*pricing.AssignedCatalog{nil,
		{Selection: "all", ProductIDs: []int64{1}, ExcludedVariants: map[int64][]int64{2: {21, 22}}},
		{Selection: "selected", ProductIDs: []int64{1, 2}, ExcludedVariants: map[int64][]int64{2: {21}}},
		{Selection: "selected"},
	}
	for _, parent := range catalogs {
		for _, child := range catalogs {
			m := Market{ID: "child", stack: map[string]pricing.CatalogStackMarket{
				"parent": {Direct: parent}, "child": {ParentID: "parent", Direct: child},
			}}
			f, err := m.ListingFilter()
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range [][2]int64{{1, 0}, {2, 21}, {2, 22}, {2, 23}, {3, 0}} {
				p, v := item[0], item[1]
				listed, err := m.ListsAny(m.ID, p, []int64{v})
				got := f.Open != slices.Contains(f.Products, p) && !slices.Contains(f.ExcludedVariants, v)
				if err != nil || got != listed {
					t.Fatalf("catalogs %+v %+v item %v filter %+v listed=%t: %v", parent, child, item, f, listed, err)
				}
			}
		}
	}
}
