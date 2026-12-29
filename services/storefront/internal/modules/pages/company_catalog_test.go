package pages

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/modules/catalog"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

func TestBuyerCatalogAcrossThemeAndSearch(t *testing.T) {
	s := newShopPages(t)
	ctx := t.Context()
	item := s.Product("Linen Tee", "linen-tee", "39")
	pen := s.Product("Trade Pen", "trade-pen", "8")
	s.Product("Retail Mug", "retail-mug", "12")
	buyer, other := s.Customer("ada@example.test"), s.Customer("other@example.test")
	s.Exec(`INSERT INTO commerce.catalog_settings DEFAULT VALUES;
 INSERT INTO commerce.catalogs(catalog_id,currency,currency_decimals,position,properties) VALUES('trade','USD',2,1,'{"name":"Trade","selection":"selected"}'),
 ('supplies','USD',2,3,'{"name":"Supplies","selection":"selected"}');
 INSERT INTO commerce.company_records(id,name) VALUES(90,'Private Company')`)
	s.Exec(`INSERT INTO commerce.catalog_products(catalog_id,product_id,position) VALUES('trade',$1,1),('supplies',$1,1),('supplies',$2,2)`, item, pen)
	s.Exec(`INSERT INTO commerce.catalog_prices(catalog_id,sale_item_id,price_minor)
 SELECT 'trade',id,2499 FROM commerce.sale_items WHERE product_id=$1
 UNION ALL SELECT 'supplies',id,1725 FROM commerce.sale_items WHERE product_id=$1`, item)
	s.Exec(`INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES(91,90,'Private Office',
 jsonb_build_object('buyers',jsonb_build_object($1::bigint::text,'ordering',$2::bigint::text,'admin'),'catalog','trade','catalog_ids',jsonb_build_array('trade','supplies'),'flexible',true,'address','{}'::jsonb))`, buyer, other)
	host := func(context.Context, string) (uuid.UUID, error) { return s.ID, nil }
	carts := cart.New(cart.Deps{DB: s.DB, Host: host, Markets: s.svc.deps.Markets, Customer: func(_ context.Context, _ uuid.UUID, session string) (cart.Customer, error) {
		switch session {
		case "ada-session":
			return cart.Customer{ID: buyer, Email: "ada@example.test"}, nil
		case "other-session":
			return cart.Customer{ID: other}, nil
		}
		return cart.Customer{}, cart.ErrSignedOut
	}})
	s.svc.deps.Cart = carts
	search := catalog.New(catalog.Deps{Cart: carts, CatalogReader: s.svc.deps.CatalogReader, Host: host, Markets: s.svc.deps.Markets})
	v := cart.Visit{Host: "shop.test", Market: "us", Locale: "en_US", Customer: "ada-session"}
	location := "91"
	_, token, err := carts.UpdateCustomer(ctx, v, storeapi.CustomerInput{LocationID: &location})
	if err != nil || token == "" {
		t.Fatalf("select company before browsing: %v", err)
	}
	v.Token = token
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
	if page := s.page(t, "/products/trade-pen", browse(v.Customer)); page.Status != 200 || !page.Private {
		t.Fatalf("item exclusive to second catalog: %d", page.Status)
	}
	if page := s.page(t, "/products/retail-mug", browse(v.Customer)); page.Status != 404 || !page.Private {
		t.Fatalf("excluded item: %d", page.Status)
	}
	checkSearch := func(t *testing.T, session string, want int64) {
		t.Helper()
		got, err := search.QueryForBuyer(ctx, "shop.test", "us", "en_US", data.ProductQuery{Search: "linen"}, token, session)
		if err != nil || len(got.Products) != 1 || got.Products[0].PriceMin != want {
			t.Fatalf("search price, want %d: %+v %v", want, got, err)
		}
	}
	checkSearch(t, v.Customer, 1725)
	retail := func(t *testing.T, session string) {
		t.Helper()
		page := s.page(t, "/products/linen-tee?catalog=trade&location_id=91", browse(session))
		if page.Status != 200 || !strings.Contains(string(page.HTML), "39.00") || strings.Contains(string(page.HTML), "17.25") {
			t.Fatal("company price escaped the selected buyer's cart")
		}
		checkSearch(t, session, 3900)
	}
	for _, session := range []string{"", "expired", "other-session"} {
		retail(t, session)
	}
	rejectSubmit := func(t *testing.T, v cart.Visit) {
		t.Helper()
		home := map[string]any{"email": "ada@example.test", "first_name": "Ada", "last_name": "Lovelace", "address_1": "1 Main St", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}
		_, _, err := carts.Submit(ctx, v, storeapi.SubmitInput{
			LocationID: location, LocationRevision: "1", BillingAddress: home, ExpectedTotal: 1725, PaymentMethod: "cod",
		})
		var refused *storeapi.CheckoutError
		if !errors.As(err, &refused) || refused.Status != 409 || refused.Code != "cart_changed" {
			t.Fatalf("stale company checkout: %v", err)
		}
	}
	t.Run("expired quote", func(t *testing.T) {
		s.Exec(`UPDATE commerce.checkout_cart_commits SET quote_expires=now()-interval '1 minute'`)
		retail(t, v.Customer)
		first, _, err := carts.Cart(ctx, v, cart.Change{Add: item, Quantity: 1})
		if err != nil || first.LocationID != "" || first.Subtotal != 3900 {
			t.Fatalf("first item after expiry: %+v %v", first, err)
		}
		checkSearch(t, v.Customer, 3900)
		shipping := map[string]any{"address_1": "Company Street"}
		if _, _, err := carts.UpdateCustomer(ctx, v, storeapi.CustomerInput{LocationID: &location, ShippingAddress: shipping}); err != nil {
			t.Fatal(err)
		}
		s.Exec(`UPDATE commerce.checkout_cart_commits SET quote_expires=now()`)
		rejectSubmit(t, v)
		for _, input := range []storeapi.CustomerInput{{LocationID: &location}, {ShippingAddress: shipping}} {
			if _, _, err := carts.UpdateCustomer(ctx, v, input); err == nil {
				t.Fatal("a stale checkout could restore an expired location or its address")
			}
		}
		ch, _, err := carts.Checkout(ctx, v)
		if err != nil || ch.LocationID != "" || ch.Cart.Subtotal != 3900 || len(ch.ShippingAddress) != 0 {
			t.Fatalf("expired checkout: %+v %v", ch, err)
		}
		checkSearch(t, v.Customer, 3900)
	})
	t.Run("incompatible market", func(t *testing.T) {
		fr := v
		fr.Token = ""
		_, token, err := carts.UpdateCustomer(ctx, fr, storeapi.CustomerInput{LocationID: &location})
		if err != nil || token == "" {
			t.Fatalf("new company cart: %v", err)
		}
		fr.Token = token
		if first, _, err := carts.Cart(ctx, fr, cart.Change{Add: item, Quantity: 1}); err != nil || first.Subtotal != 1725 {
			t.Fatalf("US company price: %+v %v", first, err)
		}
		fr.Market, fr.Locale = "fr", "fr_FR"
		page := s.page(t, "/fr/products/linen-tee", func(req *Request) {
			req.CartToken, req.Customer = fr.Token, fr.Customer
		})
		html := string(page.HTML)
		if page.Status != 200 || !page.Private || (!strings.Contains(html, "19,50") && !strings.Contains(html, "19.50")) {
			t.Fatal("market preview did not show the French price")
		}
		basket, _, err := carts.Cart(ctx, fr, cart.Change{})
		if err != nil || basket.LocationID != location || basket.Subtotal != 1950 || basket.Currency != "EUR" ||
			len(basket.Problems) == 0 || basket.Problems[0].Code != "company_catalog_unavailable" || !strings.Contains(basket.Problems[0].Message, "marché") {
			t.Fatalf("expected a blocked French preview: %+v %v", basket, err)
		}
		ch, _, err := carts.Checkout(ctx, fr)
		if err != nil || ch.Cart.Subtotal != basket.Subtotal || len(ch.Problems) == 0 || ch.Problems[0] != basket.Problems[0] || len(ch.PaymentMethods) > 0 {
			t.Fatalf("checkout disagreed with the cart: %+v %v", ch, err)
		}
		rejectSubmit(t, fr)
		if _, _, err := carts.Cart(ctx, fr, cart.Change{Add: item, Quantity: 1}); err == nil {
			t.Fatal("an incompatible catalog accepted cart edits before the buyer confirmed a location")
		}
		// The French catalog excludes this product. Browsing that market must
		// not discard the line from the buyer's original company order.
		s.Markets(strings.Replace(nativefixture.USMarket, `"catalogs":"inherit"`, `"catalogs":"custom"`, 1))
		s.Exec(`INSERT INTO commerce.catalogs(catalog_id,currency,currency_decimals,position,properties) VALUES('local','EUR',2,2,'{"name":"France","selection":"selected"}');
 INSERT INTO commerce.catalog_markets(catalog_id,market_id,position) VALUES('local','fr',1)`)
		if preview, _, err := carts.Cart(ctx, fr, cart.Change{}); err != nil || len(preview.Items) != 0 || len(preview.Problems) == 0 {
			t.Fatalf("French preview: %+v %v", preview, err)
		}
		ch, previewToken, err := carts.Checkout(ctx, fr)
		if err != nil || previewToken != fr.Token || len(ch.Cart.Items) != 0 || len(ch.Problems) == 0 || ch.Problems[0] != basket.Problems[0] ||
			ch.LocationID != location || len(ch.Locations) != 1 || ch.Locations[0].ID != location || len(ch.PaymentMethods) != 0 {
			t.Fatalf("hidden cart lost the catalog warning or location selector: %+v %v", ch, err)
		}
		rejectSubmit(t, fr)
		us := fr
		us.Market, us.Locale = "us", "en_US"
		if original, _, err := carts.Cart(ctx, us, cart.Change{}); err != nil || original.Subtotal != 1725 || original.LocationID != location {
			t.Fatalf("the preview modified the company's cart: %+v %v", original, err)
		}
		s.Markets(nativefixture.USMarket)
		personal := ""
		ch, _, err = carts.UpdateCustomer(ctx, fr, storeapi.CustomerInput{LocationID: &personal})
		if err != nil || ch.LocationID != "" || len(ch.Problems) > 0 || ch.Cart.Subtotal != 1950 {
			t.Fatalf("cannot select personal shopping: %+v %v", ch, err)
		}
		if _, _, err := carts.UpdateCustomer(ctx, fr, storeapi.CustomerInput{LocationID: &location}); err == nil {
			t.Fatal("accepted a new selection in an incompatible market")
		}
	})
	if _, _, err := carts.UpdateCustomer(ctx, v, storeapi.CustomerInput{LocationID: &location}); err != nil {
		t.Fatal(err)
	}
	checkSearch(t, v.Customer, 1725)
	s.Exec(`UPDATE commerce.company_records SET purchasing=purchasing #- ARRAY['buyers',$1::bigint::text] WHERE id=91`, buyer)
	retail(t, v.Customer)
}
