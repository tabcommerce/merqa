package account

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/storeapi"
)

func TestCompanyCartFollowsBuyerSession(t *testing.T) {
	c := newCenter(t)
	ctx := t.Context()
	item := c.Product("Book", "book", "10")
	c.TaxRate("US", "", "", "10", 1, false, true)
	buyer := c.signIn(t, "buyer@example.test")
	other := c.signIn(t, "other@example.test")
	c.Exec(`INSERT INTO commerce.catalog_settings DEFAULT VALUES;
 INSERT INTO commerce.catalogs(catalog_id,currency,currency_decimals,position,properties) VALUES('trade','USD',2,1,'{"name":"Trade","selection":"selected"}');
 INSERT INTO commerce.company_records(id,name) VALUES(90,'Business')`)
	c.Exec(`INSERT INTO commerce.catalog_products(catalog_id,product_id,position) VALUES('trade',$1,1)`, item)
	c.Exec(`INSERT INTO commerce.catalog_prices(catalog_id,sale_item_id,price_minor)
 SELECT 'trade',id,750 FROM commerce.sale_items WHERE product_id=$1`, item)
	c.Exec(`INSERT INTO commerce.company_records(id,parent_id,name,tax_id,billing_address,purchasing)
 VALUES(91,90,'Office','TX-123','{"address_1":"Accounts","city":"Austin","state":"TX","country":"US"}',
 jsonb_build_object('buyers',jsonb_build_object($1::bigint::text,'ordering'),'catalog','trade','terms',30,'review',true,
 'tax_exempt',true,'deposit_percent',20,'flexible',false,'address','{"address_1":"Receiving","city":"Austin","state":"TX","country":"US"}'::jsonb))`, buyer.Customer.ID)

	v := cart.Visit{Host: "shop.test", Market: "us", Locale: "en_US", Customer: buyer.Session}
	read := func() *storeapi.Cart {
		t.Helper()
		got, _, err := c.cart.Cart(ctx, v, cart.Change{})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, session := range []string{"", other.Session} {
		v.Customer = session
		if got := read(); len(got.Locations) != 0 || got.LocationID != "" {
			t.Fatal("empty cart exposed the directory to an unauthorized visitor")
		}
	}
	v.Customer = buyer.Session
	empty := read()
	if empty.LocationID != "" || len(empty.Locations) != 1 || empty.Locations[0].ID != "91" {
		t.Fatal("buyer cannot choose an authorized catalog before adding a product")
	}
	retail, token, err := c.cart.Cart(ctx, v, cart.Change{Add: item, Quantity: 1})
	if err != nil {
		t.Fatal(err)
	}
	v.Token = token
	if retail.LocationID != "" || len(retail.Locations) != 1 || retail.Subtotal != 1000 || retail.TaxTotal != 100 {
		t.Fatalf("personal quote: %+v", retail)
	}
	if !reflect.DeepEqual(empty.Locations, retail.Locations) {
		t.Fatal("the first product changed the buyer's location choices")
	}
	raw, err := json.Marshal(retail.Locations[0])
	var fields map[string]any
	if err != nil || json.Unmarshal(raw, &fields) != nil || !reflect.DeepEqual(fields, map[string]any{
		"id": "91", "company": "Business", "name": "Office", "terms": float64(30), "deposit_percent": float64(20), "review": true, "flexible": false,
	}) {
		t.Fatalf("unexpected cart location fields: %s", raw)
	}
	selectLocation := func(id string) *storeapi.Checkout {
		t.Helper()
		out, _, err := c.cart.UpdateCustomer(ctx, v, storeapi.CustomerInput{LocationID: &id})
		if err != nil {
			t.Fatal(err)
		}
		if out.LocationID != id || out.Cart.LocationID != id || !reflect.DeepEqual(out.Cart.Locations, retail.Locations) {
			t.Fatal("cart and checkout disagree about the selected location")
		}
		return out
	}
	business := selectLocation("91")
	if business.Cart.Subtotal != 750 || business.Cart.TaxTotal != 0 || !business.CompanyTaxExempt || business.ShippingAddress["address_1"] != "Receiving" || business.BillingAddress["address_1"] != "Accounts" {
		t.Fatalf("incorrect company pricing or addresses: %+v", business)
	}
	cartPage := read()
	check, _, err := c.cart.Checkout(ctx, v)
	if err != nil || !reflect.DeepEqual(*cartPage, check.Cart) || cartPage.LocationID != "91" || cartPage.Total != business.Cart.Total {
		t.Fatalf("selection lost after navigation: %+v %v", cartPage, err)
	}
	// A legacy address can predate the location editor's destination checks.
	c.Exec(`UPDATE commerce.company_records SET billing_address=billing_address-'postcode' WHERE id=91`)
	legacy, _, err := c.cart.Checkout(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	if len(legacy.Problems) == 0 || legacy.Problems[0].Code != "company_address_invalid" {
		t.Fatalf("no guidance for a locked legacy address: %+v %v", legacy.Problems, err)
	}
	c.Exec(`UPDATE commerce.company_records SET billing_address=billing_address||'{"postcode":"78701"}' WHERE id=91`)
	personal := selectLocation("")
	if personal.Cart.Total != retail.Total || personal.Cart.TaxTotal != retail.TaxTotal || len(personal.BillingAddress) != 0 || len(personal.ShippingAddress) != 0 {
		t.Fatalf("personal purchase retained company details: %+v", personal)
	}

	for _, session := range []string{"", other.Session} {
		selectLocation("91")
		v.Customer = session
		got := read()
		if len(got.Locations) != 0 || got.LocationID != "" || got.Total != retail.Total {
			t.Fatal("company choices or prices crossed accounts")
		}
		id := "91"
		var denied *storeapi.CheckoutError
		if _, _, err := c.cart.UpdateCustomer(ctx, v, storeapi.CustomerInput{LocationID: &id}); !errors.As(err, &denied) || denied.Status != 409 {
			t.Fatalf("unauthorized selection: %v", err)
		}
		v.Customer = buyer.Session
		if read().LocationID != "" {
			t.Fatal("reused the previous session's company selection")
		}
	}
	selectLocation("91")
	c.Exec(`UPDATE commerce.company_records SET purchasing=jsonb_set(purchasing,'{buyers}',jsonb_build_object($1::bigint::text,'inactive')),revision=revision+1 WHERE id=91`, buyer.Customer.ID)
	id := "91"
	var denied *storeapi.CheckoutError
	if _, _, err := c.cart.UpdateCustomer(ctx, v, storeapi.CustomerInput{LocationID: &id}); !errors.As(err, &denied) || denied.Status != 409 {
		t.Fatalf("reselecting a revoked location: %v", err)
	}
	if got := read(); len(got.Locations) != 0 || got.LocationID != "" || got.Total != retail.Total {
		t.Fatal("revocation did not restore retail prices")
	}
	c.Exec(`UPDATE commerce.company_records SET purchasing=jsonb_set(purchasing,'{buyers}',jsonb_build_object($1::bigint::text,'ordering')),revision=revision+1 WHERE id=91`, buyer.Customer.ID)
	if got := read(); len(got.Locations) != 1 || got.LocationID != "" || got.Total != retail.Total {
		t.Fatal("restoring access silently restored the old selection")
	}
}
