package catalogstock

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
)

type buyerCatalogDB struct {
	DBTX
	reads int
}

func (db *buyerCatalogDB) QueryRow(_ context.Context, query string, _ ...any) pgx.Row {
	db.reads++
	switch query {
	case nativeMarkets:
		return buyerRow{`[{"id":"us","primary":true},{"id":"west","parent_id":"us"}]`, "{}"}
	case nativeCatalogs:
		return buyerRow{`[
			{"id":"old","selection":"selected","product_ids":[1,2],"excluded_variants":[{"product_id":1,"variant_ids":[13]}],"currency":"USD","currency_decimals":2},
			{"id":"new","selection":"selected","product_ids":[1,3],"excluded_variants":[{"product_id":1,"variant_ids":[13,14]}],"currency":"USD","currency_decimals":2},
			{"id":"retail","market_ids":["west"],"selection":"selected","product_ids":[2,4],"currency":"USD","currency_decimals":2},
			{"id":"foreign","selection":"all","currency":"CAD","currency_decimals":2}
		]`, `{
			"old":{"11":{"price":"9","compare_at_price":"15","quantity_prices":[{"minimum_quantity":3,"price":"3"}]},"12":{"price":"9"},"2":{"price":"6"}},
			"new":{"11":{"price":"9"},"12":{"price":"7"}},
			"retail":{"2":{"price":"2"},"4":{"price":"5"}}
		}`}
	default:
		panic("unexpected query")
	}
}

type buyerRow [2]string

func (r buyerRow) Scan(dest ...any) error {
	for i, s := range r {
		*dest[i].(*[]byte) = []byte(s)
	}
	return nil
}

func TestBuyerCatalogUnionAndPrecedence(t *testing.T) {
	db := &buyerCatalogDB{}
	shop := NativeShopRow{Currency: "USD", PriceDecimals: 2}
	m, _, err := LoadBuyerCatalogs(t.Context(), New(db), shop, "west", nil, []string{"new", "old"})
	if err != nil {
		t.Fatal(err)
	}
	only, open := m.Restriction()
	slices.Sort(only)
	if open || !slices.Equal(slices.Compact(only), []int64{1, 2, 3, 4}) {
		t.Fatalf("candidate products = %v (open=%t)", only, open)
	}
	filter, err := m.ListingFilter()
	if err != nil || filter.Open || !slices.Equal(filter.ExcludedVariants, []int64{13}) {
		t.Fatalf("filter %+v: %v", filter, err)
	}
	for _, tc := range []struct {
		product, variant int64
		id               string
		unit             int64
	}{
		{1, 11, "old", 900}, {1, 12, "new", 700}, {1, 13, "", 0}, {1, 14, "old", 1000},
		{2, 0, "old", 600}, {3, 0, "new", 1000}, {4, 0, "retail", 500}, {5, 0, "", 0},
	} {
		p, listed, err := m.StorefrontPrice(tc.product, tc.variant, "10", "")
		if err != nil || listed != (tc.id != "") || p.Visible != listed || p.CatalogID != tc.id || p.Unit != tc.unit {
			t.Fatalf("%+v: got %+v, listed=%t, err=%v", tc, p, listed, err)
		}
		if tc.variant == 11 && (p.CompareAt == nil || *p.CompareAt != 1500 || !slices.Equal(p.Tiers, []QuantityPrice{{MinimumQuantity: 3, Unit: 300}})) {
			t.Fatalf("winning price details: %+v", p)
		}
		visible, err := m.ListsAny(m.ID, tc.product, []int64{tc.variant})
		if err != nil || visible != listed {
			t.Fatalf("%+v: visibility %t, %v", tc, visible, err)
		}
	}
	offer, err := m.Offer(1, 11, "10", 3)
	if err != nil || offer.CatalogID != "old" || offer.UnitMinor != 300 {
		t.Fatalf("cart break: %+v, %v", offer, err)
	}
	if db.reads != 2 {
		t.Fatalf("reads = %d", db.reads)
	}
}

func TestBuyerCatalogAvailability(t *testing.T) {
	q := New(&buyerCatalogDB{})
	shop := NativeShopRow{Currency: "USD", PriceDecimals: 2}
	for _, ids := range [][]string{{"old", "missing"}, {"foreign", "old"}, {""}} {
		if _, _, err := LoadBuyerCatalogs(t.Context(), q, shop, "us", nil, ids); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("catalogs %v: %v", ids, err)
		}
	}
	for _, assigned := range []string{"", "old"} {
		m, _, err := LoadBuyerMarket(t.Context(), q, shop, "us", nil, assigned)
		if err != nil {
			t.Fatal(err)
		}
		p, err := m.Price(4, 0, "10", "", 1)
		if err != nil || p.Visible != (assigned == "") || p.Visible && p.Unit != 1000 {
			t.Fatalf("default catalog policy with %q: %+v %v", assigned, p, err)
		}
	}
}
