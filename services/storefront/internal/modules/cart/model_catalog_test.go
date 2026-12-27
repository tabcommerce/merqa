package cart

import (
	"errors"
	"slices"
	"strconv"
	"testing"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"tabcommerce.io/storefront/internal/storeapi"
)

func TestCatalogParity(t *testing.T) {
	ctx := t.Context()
	s := newShop(t)
	s.Markets(`[
		{"id":"home","name":"Store default","primary":true,"active":true,"countries":["CA"],"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none","languages":["en_CA"]},
		{"id":"us","name":"United States","active":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none","languages":["en_US"],"parent_id":"home",
		 "inheritance":{"currency":"custom","catalogs":"custom","domain_language":"custom","shipping":"custom"}},
		{"id":"fr","name":"France","active":true,"countries":["FR"],"currency":"EUR","currency_decimals":2,"rate":"0.5","rounding":"none","languages":["fr_FR"],"parent_id":"us",
		 "inheritance":{"currency":"custom","catalogs":"inherit","domain_language":"custom","shipping":"inherit"}}]`)
	product := s.Variable("Shirt", "shirt", "Size", "Small", "Large")
	s.Exec(`UPDATE commerce.products SET metadata=coalesce(metadata,'{}')||'{"customization_fields":[{"key":"name","type":"text","label":"Name","max_length":20}]}'::jsonb WHERE id=$1`, product)
	small := s.Variant(product, "Small", "30", "publish")
	large := s.Variant(product, "Large", "15", "publish")

	// Put the unassigned company catalog first. Only a location selection
	// can authorize its prices, even for a signed-in member.
	s.Exec(`INSERT INTO commerce.catalog_settings DEFAULT VALUES;
		INSERT INTO commerce.catalogs(catalog_id,currency,currency_decimals,position,properties)
		VALUES ('trade','USD',2,1,'{"name":"Trade","selection":"selected"}'),
		       ('retail','USD',2,2,'{"name":"Retail","selection":"selected"}');
		INSERT INTO commerce.catalog_markets(catalog_id,market_id,position) VALUES ('retail','us',1)`)
	s.Exec(`INSERT INTO commerce.catalog_products(catalog_id,product_id,position)
		VALUES ('retail',$1,1),('trade',$1,1)`, product)
	s.Exec(`INSERT INTO commerce.catalog_exclusions(catalog_id,sale_item_id,variant_id,parent_position,position)
		SELECT 'retail',id,variant_id,1,1 FROM commerce.sale_items WHERE variant_id=$1`, large)
	s.Exec(`INSERT INTO commerce.catalog_prices(catalog_id,sale_item_id,price_minor,compare_at_minor)
		SELECT c.id,i.id,c.price,c.compare FROM commerce.sale_items i
		CROSS JOIN (VALUES ('retail',2450,2870),('trade',1640,NULL)) c(id,price,compare) WHERE i.variant_id=$1`, small)
	s.Exec(`INSERT INTO commerce.catalog_price_tiers(catalog_id,sale_item_id,minimum_quantity,price_minor)
		SELECT p.catalog_id,p.sale_item_id,t.qty,t.price FROM commerce.catalog_prices p
		JOIN (VALUES ('retail',5,1810),('retail',3,2120),('trade',3,1250)) t(id,qty,price)
		ON p.catalog_id=t.id`)
	s.Exec(`INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES
		(90,NULL,'Business','{}'),
		(91,90,'Branch',jsonb_build_object('buyers',jsonb_build_object($1::bigint::text,'ordering'),
			'catalog','trade','terms',30,'flexible',true,'address','{}'::jsonb))`, s.customer)

	reader := commerceread.Reader{DB: s.DB}
	page, err := reader.Page(ctx, s.ID, data.Context{Market: "us", Locale: "en_US"},
		data.PageDataRequest{Route: data.Route{Kind: "product", Path: "shirt"}})
	if err != nil {
		t.Fatal(err)
	}
	if p := page.Product; p == nil || len(p.Variants) != 1 || p.Variants[0].ID != strconv.FormatInt(small, 10) || p.Variants[0].Price != 2450 {
		t.Fatalf("retail page must show only the included variant at its fixed price: %+v", p)
	}
	v := page.Product.Variants[0]
	want := []data.QuantityPrice{{MinimumQuantity: 3, Price: 2120}, {MinimumQuantity: 5, Price: 1810}}
	if v.CompareAtPrice == nil || *v.CompareAtPrice != 2870 || !slices.Equal(v.QuantityPrices, want) {
		t.Fatalf("retail comparison price and ordered tiers: %+v", v)
	}
	if _, _, err := s.svc.Cart(ctx, s.visit(""), Change{Add: large, Quantity: 1}); refused(err) != "product_unavailable" {
		t.Fatalf("excluded variant reached the cart: %v", err)
	}

	// Editing the base price must not override either catalog.
	s.Exec(`UPDATE commerce.product_variants SET regular_price=35 WHERE id=$1`, small)
	for _, tc := range []struct {
		qty  int
		unit int64
	}{{1, 2450}, {2, 2450}, {3, 2120}, {4, 2120}, {5, 1810}} {
		c, _ := s.add(t, "", small, tc.qty)
		if c.Currency != "USD" || c.Subtotal != int64(tc.qty)*tc.unit {
			t.Fatalf("retail quantity %d at %d: %+v", tc.qty, tc.unit, c)
		}
	}
	_, token, err := s.svc.Cart(ctx, s.visit(""), Change{Add: small, Quantity: 1, Customization: map[string]string{"name": "Ada"}})
	if err != nil {
		t.Fatal(err)
	}
	split, _, err := s.svc.Cart(ctx, s.visit(token), Change{Add: small, Quantity: 2, Customization: map[string]string{"name": "Lin"}})
	if err != nil || len(split.Items) != 2 || split.Subtotal != 3*2120 {
		t.Fatalf("customizations did not reach the same quantity break: %+v %v", split, err)
	}
	for _, item := range split.Items {
		if item.Subtotal != int64(item.Quantity)*2120 || item.CompareAtSubtotal == nil || *item.CompareAtSubtotal != int64(item.Quantity)*2870 {
			t.Fatalf("customized line did not receive its tier and comparison: %+v", item)
		}
	}

	fr := Visit{Host: "shop.test", Market: "fr", Locale: "fr_FR"}
	c, _, err := s.svc.Cart(ctx, fr, Change{Add: small, Quantity: 3})
	if err != nil || c.Currency != "EUR" || c.Subtotal != 3*1060 || len(c.Items) != 1 || c.Items[0].CompareAtSubtotal == nil || *c.Items[0].CompareAtSubtotal != 3*1435 {
		t.Fatalf("the child market must convert its inherited tier at 0.5: %+v %v", c, err)
	}

	visit := s.visit("")
	visit.Customer = "ada"
	c, visit.Token, err = s.svc.Cart(ctx, visit, Change{Add: small, Quantity: 3})
	if err != nil || c.Subtotal != 3*2120 {
		t.Fatalf("member without a location must pay retail: %+v %v", c, err)
	}
	location := "91"
	in := storeapi.CustomerInput{BillingAddress: home, ShippingAddress: home, LocationID: &location}
	ch, _, err := s.svc.UpdateCustomer(ctx, visit, in)
	if err != nil || len(ch.Locations) != 1 || ch.LocationID != location || ch.Cart.Subtotal != 3*1250 {
		t.Fatalf("company location did not select its own tier: %+v %v", ch, err)
	}
	submit := storeapi.SubmitInput{BillingAddress: home, ShippingAddress: home, LocationID: location,
		LocationRevision: ch.Locations[0].Revision, ExpectedTotal: ch.Cart.Total, PaymentMethod: "company_terms"}
	s.Exec(`UPDATE commerce.catalog_price_tiers SET price_minor=1234 WHERE catalog_id='trade' AND minimum_quantity=3`)
	if _, _, err := s.svc.Submit(ctx, visit, submit); refused(err) != "total_changed" || s.Count(`SELECT count(*) FROM commerce.orders`) != 0 {
		t.Fatalf("a stale company quote must not create an order: %v", err)
	}
	ch, _, err = s.svc.UpdateCustomer(ctx, visit, in)
	if err != nil || ch.Cart.Subtotal != 3*1234 {
		t.Fatalf("updated company quote: %+v %v", ch, err)
	}
	submit.ExpectedTotal = ch.Cart.Total
	if _, _, err := s.svc.Submit(ctx, visit, submit); err != nil {
		t.Fatal(err)
	}
	if s.Count(`SELECT count(*) FROM commerce.order_lines l JOIN commerce.orders o ON o.id=l.order_id
		WHERE o.business_purchase->>'location_id'='91' AND o.business_purchase->>'catalog'='trade'
		AND l.product_id=$1 AND l.variant_id=$2 AND l.quantity=3 AND l.unit_price=12.34 AND l.total_net=37.02`, product, small) != 1 {
		t.Fatal("order did not snapshot the selected company catalog and confirmed tier")
	}

	// A stale market assignment must never reinterpret nominal prices.
	s.Exec(`INSERT INTO commerce.catalogs(catalog_id,currency,currency_decimals,position,properties)
		VALUES ('wrong-currency','EUR',2,3,'{"selection":"all"}'),('wrong-precision','USD',3,4,'{"selection":"all"}')`)
	for _, id := range []string{"wrong-currency", "wrong-precision"} {
		s.Exec(`UPDATE commerce.catalog_markets SET catalog_id=$1 WHERE market_id='us'`, id)
		if _, _, err := s.svc.Cart(ctx, s.visit(""), Change{Add: small, Quantity: 1}); !errors.Is(err, ErrMarket) {
			t.Fatalf("%s must block the sale: %v", id, err)
		}
	}
}
