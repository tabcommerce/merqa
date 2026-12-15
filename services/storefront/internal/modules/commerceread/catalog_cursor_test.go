package commerceread

import (
	"errors"
	"slices"
	"testing"
	"time"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

func TestPublicListingCursor(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Exec("INSERT INTO commerce.products(title,slug,status,product_kind,regular_price) SELECT 'Hat '||i,'hat-'||i,'active','simple',i FROM generate_series(1,5)i")
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	reader := Reader{DB: db, CursorKey: key}
	run := func(q data.ProductQuery, want int) *data.ProductQueryResult {
		t.Helper()
		v, err := reader.Query(t.Context(), s.ID, data.Context{}, q)
		var api *storeapi.Error
		if want != 200 {
			if !errors.As(err, &api) || api.Status != want {
				t.Errorf("%+v: expected %d, got %v", q, want, err)
			}
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	hidden := s.ID64("INSERT INTO commerce.collections(title,slug,mode,storefront_visible) VALUES ('Hidden','hidden','manual',false) RETURNING id")
	run(data.ProductQuery{Collection: hidden}, 404)
	run(data.ProductQuery{Collection: hidden + 100}, 404)
	for _, q := range []data.ProductQuery{{First: 2, Last: 1}, {First: 2, Page: 1}, {Last: 1, PerPage: 2}, {Before: "bad"}, {After: "bad"}, {First: 2, Sort: "title-descending"}, {First: 2, After: "bad"}} {
		run(q, 400)
	}
	first := run(data.ProductQuery{First: 2}, 200)
	p := first.PageInfo
	if p == nil || p.EndCursor == nil || p.StartCursor == nil || !p.HasNextPage || p.HasPreviousPage || first.Pages != 0 || first.Page != 0 || len(first.Products) != 2 {
		t.Fatalf("first page missing cursors or wrong flags: %+v", p)
	}
	second := run(data.ProductQuery{First: 3, After: *p.EndCursor}, 200)
	if len(second.Products) != 3 || second.PageInfo.HasNextPage || !second.PageInfo.HasPreviousPage || second.PageInfo.StartCursor == nil {
		t.Fatalf("second: %+v", second.PageInfo)
	}
	all := run(data.ProductQuery{}, 200)
	if !slices.EqualFunc(append(first.Products, second.Products...), all.Products, func(a, b data.Product) bool { return a.ID == b.ID }) {
		t.Fatal("wrong order")
	}
	back := run(data.ProductQuery{Last: 2, Before: *second.PageInfo.StartCursor}, 200)
	if len(back.Products) != 2 || back.Products[0].ID != first.Products[0].ID || back.PageInfo.HasPreviousPage || !back.PageInfo.HasNextPage {
		t.Fatal("backward page")
	}
	empty := run(data.ProductQuery{First: 2, After: *second.PageInfo.EndCursor}, 200)
	if len(empty.Products) != 0 || empty.PageInfo.StartCursor != nil || empty.PageInfo.EndCursor != nil || empty.PageInfo.HasNextPage {
		t.Fatal("past end")
	}
	run(data.ProductQuery{Search: "Hat", First: 1, After: *p.EndCursor}, 409)
	s.Exec("UPDATE commerce.products SET online_store=false WHERE slug='hat-2'")
	run(data.ProductQuery{First: 1, After: *p.EndCursor}, 409)
}

func TestCatalogCursorLifetimeAndIntegrity(t *testing.T) {
	now := time.Unix(1800000000, 0)
	signer := catalogCursor{key: "test"}
	token := *signer.encode(21, now)
	if pos, err := signer.decode(token, now.Add(15*time.Minute-time.Second)); err != nil || pos != 21 {
		t.Fatalf("valid cursor: %d, %v", pos, err)
	}
	for _, tc := range []struct {
		token   string
		elapsed time.Duration
		code    string
	}{
		{token, 15 * time.Minute, "merqa_cursor_expired"},
		{"B" + token[1:], time.Second, "merqa_bad_cursor"},
		{token[:9], time.Second, "merqa_bad_cursor"},
	} {
		_, err := signer.decode(tc.token, now.Add(tc.elapsed))
		var api *storeapi.Error
		if !errors.As(err, &api) || api.Code != tc.code {
			t.Errorf("expected %s, got %v", tc.code, err)
		}
	}
}
