package pages

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/modules/catalog"
	"tabcommerce.io/storefront/internal/storeapi"
)

func TestBuyerCatalogAcrossThemeAndSearch(t *testing.T) {
	s := newShopPages(t)
	ctx := t.Context()
	item := s.Product("Linen Tee", "linen-tee", "39")
	s.Product("Retail Mug", "retail-mug", "12")
	buyer, other := s.Customer("ada@example.test"), s.Customer("other@example.test")
	s.Exec(`INSERT INTO commerce.catalog_settings DEFAULT VALUES;
 INSERT INTO commerce.catalogs(catalog_id,currency,currency_decimals,position,properties) VALUES('trade','USD',2,1,'{"name":"Trade","selection":"selected"}');
 INSERT INTO commerce.company_records(id,name) VALUES(90,'Private Company')`)
	s.Exec(`INSERT INTO commerce.catalog_products(catalog_id,product_id,position) VALUES('trade',$1,1)`, item)
	s.Exec(`INSERT INTO commerce.catalog_prices(catalog_id,sale_item_id,price_minor)
 SELECT 'trade',id,1725 FROM commerce.sale_items WHERE product_id=$1`, item)
	s.Exec(`INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES(91,90,'Private Office',
 jsonb_build_object('buyers',jsonb_build_object($1::bigint::text,'ordering',$2::bigint::text,'admin'),'catalog','trade','flexible',true,'address','{}'::jsonb))`, buyer, other)
	host := func(context.Context, string) (uuid.UUID, error) { return s.ID, nil }
	carts := cart.New(cart.Deps{DB: s.DB, Host: host, Markets: s.svc.deps.Markets, Customer: func(_ context.Context, _ uuid.UUID, session string) (cart.Customer, error) {
		switch session {
		case "ada-session":
			return cart.Customer{ID: buyer}, nil
		case "other-session":
			return cart.Customer{ID: other}, nil
		}
		return cart.Customer{}, cart.ErrSignedOut
	}})
	s.svc.deps.Cart = carts
	search := catalog.New(catalog.Deps{Cart: carts, CatalogReader: s.svc.deps.CatalogReader, Host: host, Markets: s.svc.deps.Markets})
	v := cart.Visit{Host: "shop.test", Market: "us", Locale: "en_US", Customer: "ada-session"}
	_, token, err := carts.Cart(ctx, v, cart.Change{Add: item, Quantity: 1})
	if err != nil {
		t.Fatal(err)
	}
	v.Token = token
	location := "91"
	if _, _, err := carts.UpdateCustomer(ctx, v, storeapi.CustomerInput{LocationID: &location}); err != nil {
		t.Fatal(err)
	}
	browse := func(session string) func(*Request) {
		return func(req *Request) {
			req.CartToken, req.Customer = token, session
		}
	}
	for _, path := range []string{"/products/linen-tee", "/collections/all", "/search?q=linen"} {
		page := s.page(t, path, browse(v.Customer))
		html := string(page.HTML)
		if page.Status != 200 || !page.Private || !page.Dynamic || len(page.Tags) != 0 || !strings.Contains(html, "17.25") || strings.Contains(html, "Private Office") || strings.Contains(html, token) || strings.Contains(html, v.Customer) {
			t.Fatalf("company page %s: status %d, private %t, dynamic %t", path, page.Status, page.Private, page.Dynamic)
		}
	}
	req := Request{StoreID: s.ID, Origin: "https://shop.test", Path: "/products/linen-tee", Theme: s.theme}
	browse(v.Customer)(&req)
	parts, err := s.svc.Sections(s.ctx, req, []string{"main"})
	if err != nil || !parts.Private || !parts.Dynamic || len(parts.Tags) != 0 || !strings.Contains(string(parts.Sections["main"]), "17.25") {
		t.Fatalf("company section: status %d, private %t, error %v", parts.Status, parts.Private, err)
	}
	if page := s.page(t, "/products/retail-mug", browse(v.Customer)); page.Status != 404 || !page.Private {
		t.Fatalf("excluded item: %d", page.Status)
	}
	checkSearch := func(session string, want int64) {
		t.Helper()
		got, err := search.QueryForBuyer(ctx, "shop.test", "us", "en_US", data.ProductQuery{Search: "linen"}, token, session)
		if err != nil || len(got.Products) != 1 || got.Products[0].PriceMin != want {
			t.Fatalf("search price, want %d: %+v %v", want, got, err)
		}
	}
	checkSearch(v.Customer, 1725)
	retail := func(session string) {
		t.Helper()
		page := s.page(t, "/products/linen-tee?catalog=trade&location_id=91", browse(session))
		if page.Status != 200 || !strings.Contains(string(page.HTML), "39.00") || strings.Contains(string(page.HTML), "17.25") {
			t.Fatal("company price escaped the selected buyer's cart")
		}
		checkSearch(session, 3900)
	}
	for _, session := range []string{"", "expired", "other-session"} {
		retail(session)
	}
	s.Exec(`UPDATE commerce.checkout_cart_commits SET quote_expires=now()-interval '1 minute'`)
	checkSearch(v.Customer, 3900)
	s.Exec(`UPDATE commerce.checkout_cart_commits SET quote_expires=now()+interval '1 hour'`)
	checkSearch(v.Customer, 1725)
	s.Exec(`UPDATE commerce.company_records SET purchasing=purchasing #- ARRAY['buyers',$1::bigint::text] WHERE id=91`, buyer)
	retail(v.Customer)
}
