package bootstrap

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

// Exercise the same session and wire responses across a theme cart, the
// platform checkout, the receipt and the authenticated account center.
func testCompanyPurchase(t *testing.T, s, guest *shopper, store nativefixture.Store) {
	const api = "/api/storefront/v1/"
	const id = "9007199254740993"
	store.Exec(`INSERT INTO commerce.company_records(id,name) VALUES(601,'Harbor Supply');
 INSERT INTO commerce.company_records(id,parent_id,name,purchasing,tax_id,note)
 SELECT 9007199254740993,601,'Austin',jsonb_build_object(
 'buyers',jsonb_build_object(id::text,'ordering'),'terms',30,'deposit_percent',25,
 'tax_exempt',true,'address','{"country":"US","state":"TX","city":"Austin","postcode":"73301","address_1":"12 Market St"}'::jsonb),
 'private-number','private-note' FROM commerce.customers WHERE email='ada@example.test'`)
	item := store.Product("Canvas Bag", "canvas-bag", "35")
	store.TrackProduct(item, 10)
	if w := guest.send("GET", api+"account", "", ""); w.Code != 200 || strings.Contains(w.Body.String(), "company_locations") {
		t.Fatal("guest received company access")
	}
	var profile struct {
		Locations []struct{ ID, Company, Role string } `json:"company_locations"`
	}
	s.data("GET", api+"account", "", "", &profile)
	if len(profile.Locations) != 1 || profile.Locations[0].ID != id || profile.Locations[0].Role != "ordering" {
		t.Fatalf("missing location: %+v", profile)
	}
	type cart struct {
		Locations []struct{ ID string } `json:"company_locations"`
		Selected  string                `json:"company_location_id"`
		Total     int                   `json:"total"`
	}
	var basket cart
	s.data("GET", api+"cart", "", "", &basket)
	if len(basket.Locations) != 1 || basket.Locations[0].ID != id || basket.Selected != "" {
		t.Fatalf("cart: %+v", basket)
	}
	var selected struct{ Cart cart }
	s.data("PUT", api+"checkout/customer", `{"company_location_id":"`+id+`"}`, "", &selected)
	if selected.Cart.Selected != id {
		t.Fatal("company selection did not reach the cart")
	}
	s.data("POST", api+"cart/items", fmt.Sprintf(`{"id":%d,"quantity":1}`, item), "", &basket)
	if basket.Selected != id {
		t.Fatal("first item did not use the selected catalog")
	}
	if w := s.send("GET", api+"cart", "", ""); w.Code != 200 || !strings.Contains(w.Body.String(), id) || strings.Contains(w.Body.String(), "12 Market St") || strings.Contains(w.Body.String(), "private-") {
		t.Fatal("unexpected public cart fields")
	}
	s.page("/cart", 200)
	s.page("/checkout", 200)
	var checkout struct {
		Cart      cart
		Selected  string                        `json:"company_location_id"`
		Locations []struct{ Revision string }   `json:"company_locations"`
		Deposit   struct{ Amount, Balance int } `json:"company_deposit"`
	}
	s.data("GET", api+"checkout", "", "", &checkout)
	if checkout.Selected != id || len(checkout.Locations) != 1 || checkout.Deposit.Amount != 1000 || checkout.Deposit.Balance != 3000 {
		t.Fatalf("checkout: %+v", checkout)
	}
	home := map[string]string{"email": "ada@example.test", "first_name": "Ada", "last_name": "Lovelace", "address_1": "1 Main St", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}
	body, _ := json.Marshal(map[string]any{"billing_address": home, "shipping_address": home, "payment_method": "company_terms", "expected_total": checkout.Cart.Total, "company_location_id": id, "company_revision": checkout.Locations[0].Revision, "purchase_order": "PO-401"})
	var placed struct {
		Order struct {
			ReceivedURL string `json:"received_url"`
		}
	}
	s.data("POST", api+"checkout", string(body), "", &placed)
	received, err := url.Parse(placed.Order.ReceivedURL)
	if err != nil || received.Query().Get("key") == "" {
		t.Fatal("missing receipt")
	}
	type summary struct {
		ID       string
		Purchase struct {
			LocationID string `json:"location_id"`
			PO         string `json:"po"`
		} `json:"company_purchase"`
		Deposit struct{ Amount, Balance int } `json:"company_deposit"`
		PayURL  string                        `json:"pay_url"`
	}
	check := func(o summary) {
		t.Helper()
		if o.Purchase.LocationID != id || o.Purchase.PO != "PO-401" || o.Deposit.Amount != 1000 || o.Deposit.Balance != 3000 || o.PayURL != "" {
			t.Fatalf("company order: %+v", o)
		}
	}
	var receipt struct{ Order summary }
	s.data("POST", api+"orders/receipt", `{"key":"`+received.Query().Get("key")+`"}`, "", &receipt)
	check(receipt.Order)
	var history struct{ Orders []summary }
	s.data("GET", api+"account/orders", "", "", &history)
	if len(history.Orders) == 0 {
		t.Fatal("missing orders")
	}
	check(history.Orders[0])
	var detail summary
	s.data("GET", api+"account/orders/"+history.Orders[0].ID, "", "", &detail)
	check(detail)
}
