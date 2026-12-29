package discounts

import (
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// A sample shop provides a signed-in buyer through the regular storefront
// handlers without requiring a mail provider or a prebuilt order fixture.
func companyBuyer(t *testing.T, s *store) (*shopper, string, string) {
	t.Helper()
	s.exec("UPDATE stores SET samples_installed=true, password_enabled=true, password='sample', sample_payment=true")
	b := s.shopper()
	origin := "http://" + s.host
	req := httptest.NewRequest("POST", origin+"/password", strings.NewReader("password=sample"))
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.shop.ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("sample shop: %d", w.Code)
	}
	for _, c := range w.Result().Cookies() {
		b.cookies[c.Name] = c.Value
	}
	var profile struct {
		Customer struct {
			ID    int64
			Email string
		}
	}
	if err := b.must("POST", "account/sample-session", struct{}{}, &profile); err != nil || profile.Customer.ID <= 0 {
		t.Fatalf("sample buyer: %v", err)
	}
	return b, strconv.FormatInt(profile.Customer.ID, 10), profile.Customer.Email
}

// The submitted quote, including any discount, must survive the real round
// trip through the order editor. Never create or modify an order with SQL.
func TestCompanyApprovalEndToEnd(t *testing.T) {
	for _, tc := range []struct {
		name                                     string
		total, deposit                           int64
		cents, percent                           int
		free, newPercent, rename, billing, moved bool
		note, newPrice, euro, discount           bool
		virtual, noTracking, editStreet          bool
		personal, newTerms, fixedShip, revoked   bool
		catalogs, replaceSecond                  bool
	}{
		{name: "shipping only", total: 500, free: true, note: true},
		{name: "rounded to zero", total: 501, cents: 1},
		{name: "digital rounded to zero", total: 1, cents: 1, virtual: true},
		{name: "digital rounded to full", total: 1, cents: 1, percent: 75, virtual: true},
		{name: "half cent rounds up", total: 502, deposit: 1, cents: 2},
		{name: "changed percent still rounds to zero", total: 501, cents: 1, newPercent: true},
		{name: "renamed fixed shipping", total: 1500, deposit: 250, rename: true, fixedShip: true},
		{name: "renamed billing", total: 1500, deposit: 250, rename: true, billing: true},
		{name: "renamed with moved shipping", total: 1500, deposit: 250, rename: true, fixedShip: true, moved: true},
		{name: "renamed with moved billing", total: 1500, deposit: 250, rename: true, billing: true, moved: true},
		{name: "discounted market engravings", total: 1150, deposit: 225, euro: true, discount: true, editStreet: true, newPrice: true, note: true},
		{name: "price changed", total: 1500, deposit: 250, newPrice: true},
		{name: "fixed physical discount", total: 1400, deposit: 225, discount: true, fixedShip: true},
		{name: "buyer revoked", total: 1500, deposit: 250, revoked: true},
		{name: "price and location note", total: 1500, deposit: 250, newPrice: true, note: true},
		{name: "market and location note", total: 750, deposit: 125, euro: true, note: true},
		{name: "discount and location note", total: 1400, deposit: 225, discount: true, note: true},
		{name: "fixed virtual discount", total: 900, deposit: 225, virtual: true, discount: true},
		{name: "tracking disabled", total: 1500, deposit: 250, noTracking: true},
		{name: "two engravings and street edit", total: 2500, deposit: 500, editStreet: true},
		{name: "personal draft", total: 1500, deposit: 250, personal: true},
		{name: "terms changed", total: 1500, deposit: 250, newTerms: true},
		{name: "catalogs reordered", total: 1200, deposit: 175, catalogs: true},
		{name: "catalogs second replaced", total: 1200, deposit: 175, catalogs: true, replaceSecond: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := startStore(t)
			s.exec(`UPDATE shipping_options SET rates='[{"id":"flat","type":"flat","cost":"5"}]'`)
			query := ""
			if tc.euro {
				s.exec(`UPDATE store_markets SET markets=markets || '[{"id":"fr","name":"France","active":true,"countries":["FR"],"currency":"EUR","currency_decimals":2,"rate":"0.5","rounding":"none","languages":["fr_FR"],"parent_id":"us","inheritance":{"currency":"custom","catalogs":"inherit","domain_language":"custom","shipping":"inherit"}}]'::jsonb, version=version+1`)
				query = "?market=fr&locale=fr_FR"
			}
			tracked := !tc.noTracking
			s.exec(`UPDATE commerce.store_settings SET manage_stock_enabled=$1, checkout_settings='{"checkout":{"registration_account":"yes"}}'`, tracked)
			var product int64
			if err := s.scalar(&product, `INSERT INTO commerce.products(title,slug,status,online_store,product_kind,regular_price,stock_status,tax_status,tax_class,manage_stock,backorders,virtual,metadata)
VALUES ('Badge','badge','active',true,'simple',10,'instock','taxable','',true,'no',$1,
'{"customization_fields":[{"key":"name","type":"text","required":true,"label":"Name","max_length":24}]}') RETURNING id`, tc.virtual); err != nil {
				t.Fatal(err)
			}
			if tc.cents > 0 {
				s.exec("UPDATE commerce.products SET regular_price=$1::int/100.0 WHERE id=$2", tc.cents, product)
			}
			s.exec("INSERT INTO commerce.stock_locations(location_id,rank,active,fulfills_online,country_code) VALUES(1,1,true,true,'US')")
			s.exec("INSERT INTO commerce.stock_owners(owner_id) VALUES($1) ON CONFLICT DO NOTHING", product)
			s.exec("INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES($1,1,10)", product)
			b, buyer, email := companyBuyer(t, s)
			addr := address(email)
			if tc.euro {
				addr["country"], addr["city"], addr["postcode"], addr["state"] = "FR", "Paris", "75001", ""
			}
			fixed := map[string]any{}
			if tc.virtual || tc.fixedShip {
				fixed = home
			}
			policy := map[string]any{"buyers": map[string]string{buyer: "ordering"}, "catalog": "", "terms": 30, "review": true, "flexible": !tc.virtual && !tc.fixedShip, "tax_exempt": true, "deposit_percent": 25, "address": fixed}
			admin := func(method, path string, body, out any) {
				t.Helper()
				if err := s.adminCall(method, path, body, out); err != nil {
					t.Fatal(err)
				}
			}
			const directory = "custom-data/companies"
			var company, location struct{ ID, Revision string }
			create := map[string]any{"id": "0", "parent": "0", "name": "Acme", "expected_revision": "0", "expected_schema_revision": "0", "idempotency_key": uuid.NewString()}
			admin("POST", directory, create, &company)
			create["parent"], create["name"], create["purchasing"], create["idempotency_key"] = company.ID, "Office", policy, uuid.NewString()
			if tc.billing {
				create["billing_address"] = home
			}
			if tc.percent > 0 {
				policy["deposit_percent"] = tc.percent
			}
			if tc.catalogs {
				createCompanyCatalogs(t, admin)
				policy["catalog"] = "base"
			}
			admin("POST", directory, create, &location)
			if tc.catalogs {
				location.Revision = assignTradeCatalog(t, admin, location.ID, location.Revision)
			}
			shop := func(method, path string, body, out any) {
				t.Helper()
				if err := b.must(method, path+query, body, out); err != nil {
					t.Fatal(err)
				}
			}
			shop("PUT", "checkout/customer", map[string]any{"company_location_id": location.ID}, nil)
			names := []string{"Ada"}
			if tc.editStreet {
				names = append(names, "Lin")
			}
			for _, name := range names {
				shop("POST", "cart/items", map[string]any{"id": product, "quantity": 1, "customization": map[string]string{"name": name}}, nil)
			}
			if tc.catalogs {
				var result struct {
					Products []struct {
						Slug  string
						Price int64 `json:"price_min"`
					}
				}
				shop("POST", "products/query", map[string]string{"search": "Badge"}, &result)
				if len(result.Products) != 1 || result.Products[0].Slug != "badge" || result.Products[0].Price != 700 {
					t.Fatalf("search must use the lower price from the second catalog: %+v", result)
				}
			}
			if tc.discount || tc.free {
				points := 1000
				if tc.free {
					points = 10000
				}
				if _, _, err := s.rule(map[string]any{"method": "code", "title": "Welcome", "code": "WELCOME10", "definition": map[string]any{"version": 1, "action": map[string]any{"kind": "percent", "basis_points": points}}}); err != nil {
					t.Fatal(err)
				}
				shop("POST", "cart/coupons", map[string]string{"code": "WELCOME10"}, nil)
			}
			body := map[string]any{"billing_address": addr, "shipping_address": addr, "company_location_id": location.ID}
			var check struct {
				Cart    cartView
				Deposit struct{ Amount int64 } `json:"company_deposit"`
			}
			shop("PUT", "checkout/customer", body, &check)
			if check.Cart.Total != tc.total || check.Deposit.Amount != tc.deposit {
				t.Fatalf("checkout: %+v", check)
			}
			body["payment_method"], body["expected_total"], body["company_revision"] = "company_terms", tc.total, location.Revision
			shop("POST", "checkout", body, nil)
			var id int64
			if err := s.scalar(&id, "SELECT id FROM commerce.orders WHERE order_state='checkout-draft' AND source='storefront'"); err != nil {
				t.Fatal(err)
			}
			read := func() (string, map[string]any) {
				t.Helper()
				var d struct {
					Version string
					Order   map[string]any
				}
				admin("GET", fmt.Sprintf("orders/%d/draft", id), nil, &d)
				if d.Order["company_location_id"] != location.ID {
					t.Fatalf("draft: %+v", d)
				}
				return d.Version, d.Order
			}
			// Include stable line IDs and the complete customization payload in
			// the comparison, not just the concatenated text on the packing slip.
			snapshot := func() string {
				t.Helper()
				var raw string
				if err := s.scalar(&raw, `SELECT jsonb_build_array(o.market_id,o.currency,o.exchange_rate,o.total_amount,o.discount_total,o.shipping_total,o.shop_total_minor,o.business_purchase,o.billing_address,o.shipping_address->'company',
(SELECT jsonb_agg(jsonb_build_array(id,quantity,total_net,customization) ORDER BY id) FROM commerce.order_lines WHERE order_id=o.id))::text FROM commerce.orders o WHERE o.id=$1`, id); err != nil {
					t.Fatal(err)
				}
				return raw
			}
			before := snapshot()
			if tc.catalogs {
				var matched bool
				if err := s.scalar(&matched, `SELECT business_purchase->>'catalog'='base' AND business_purchase->'catalog_ids'='["base","trade"]'::jsonb
					 FROM commerce.orders WHERE id=$1`, id); err != nil || !matched {
					t.Fatalf("missing assigned catalogs on checkout draft: %s (%v)", before, err)
				}
				// The replacement offers the same prices, but the agreement changed.
				ids := []string{"trade", "base"}
				if tc.replaceSecond {
					ids = []string{"base", "alternate"}
				}
				policy["catalog"], policy["catalog_ids"] = ids[0], ids
				create["id"], create["expected_revision"], create["idempotency_key"] = location.ID, location.Revision, uuid.NewString()
				var saved struct {
					Purchasing struct {
						CatalogIDs []string `json:"catalog_ids"`
					}
				}
				admin("POST", directory, create, &saved)
				if !slices.Equal(saved.Purchasing.CatalogIDs, ids) {
					t.Fatalf("wanted assignment %v, got %+v", ids, saved)
				}
			}
			for _, name := range names {
				if !strings.Contains(before, `"value": "`+name+`"`) {
					t.Fatalf("missing engraving: %s", before)
				}
			}
			if tc.newPrice {
				s.exec("UPDATE commerce.products SET regular_price=20 WHERE id=$1", product)
			}
			if tc.rename {
				admin("POST", directory, map[string]any{"id": company.ID, "parent": "0", "name": "New Acme", "expected_revision": company.Revision, "expected_schema_revision": "0", "idempotency_key": uuid.NewString()}, nil)
			}
			if tc.note || tc.newTerms || tc.revoked || tc.newPercent || tc.moved {
				update := map[string]any{"parent": company.ID, "id": location.ID, "name": "Office", "expected_revision": location.Revision, "expected_schema_revision": "0", "idempotency_key": uuid.NewString(), "note": "Internal note"}
				if tc.newPercent {
					policy["deposit_percent"] = 30
					update["purchasing"] = policy
				}
				if tc.moved {
					moved := maps.Clone(home)
					moved["address_1"] = "10 Main St"
					if tc.billing {
						update["billing_address"] = moved
					} else {
						policy["address"] = moved
						update["purchasing"] = policy
					}
				}
				if tc.revoked {
					policy["buyers"] = map[string]string{}
					update["purchasing"] = policy
				}
				if tc.newTerms {
					policy["terms"] = 60
					update["purchasing"] = policy
				}
				admin("POST", directory, update, nil)
			}
			version, order := read()
			order["status"] = "pending"
			if lines, ok := order["shipping_lines"].([]any); ok {
				for _, line := range lines {
					delete(line.(map[string]any), "tax")
				}
			}
			if tc.editStreet {
				order["shipping"].(map[string]any)["address_1"] = "2 Market Street"
			}
			if tc.personal {
				delete(order, "company_location_id")
				order["status"] = "checkout-draft"
			}
			request := map[string]any{"key": uuid.NewString(), "id": id, "expected_version": version, "order": order}
			var result struct{ Status, Message string }
			admin("POST", "orders/manual", request, &result)
			wantStock := 10
			if tc.personal || tc.newTerms || tc.revoked || tc.newPercent || tc.moved || tc.replaceSecond {
				if tc.replaceSecond && !strings.Contains(result.Message, "catalog") {
					t.Fatalf("expected catalog change refusal: %+v", result)
				}
				if result.Status != "failed" || result.Message == "" {
					t.Fatalf("unsafe edit: %+v", result)
				}
				if fresh, _ := read(); fresh != version {
					t.Fatal("refusal changed the draft")
				}
			} else {
				if result.Status != "saved" {
					t.Fatalf("approval: %+v", result)
				}
				admin("POST", "orders/manual", request, &result)
				if result.Status != "saved" {
					t.Fatalf("replay: %+v", result)
				}
				if tracked {
					wantStock -= len(names)
				}
				var state string
				if err := s.scalar(&state, "SELECT order_state FROM commerce.orders WHERE id=$1", id); err != nil || state != "pending" {
					t.Fatalf("state %s: %v", state, err)
				}
				if tc.editStreet {
					var street string
					if err := s.scalar(&street, "SELECT shipping_address->>'address_1' FROM commerce.orders WHERE id=$1", id); err != nil || street != "2 Market Street" {
						t.Fatalf("street %q: %v", street, err)
					}
				}
			}
			if after := snapshot(); after != before {
				t.Fatalf("approval changed the quote or customizations: %s -> %s", before, after)
			}
			var stock int
			if err := s.scalar(&stock, "SELECT quantity FROM commerce.stock_balances WHERE owner_id=$1 AND location_id=1", product); err != nil || stock != wantStock {
				t.Fatalf("stock %d, want %d: %v", stock, wantStock, err)
			}
		})
	}
}

func createCompanyCatalogs(t *testing.T, admin func(string, string, any, any)) {
	t.Helper()
	var current struct{ Version string }
	admin("GET", "catalogs", nil, &current)
	catalog := func(id string, percent int) map[string]any {
		return map[string]any{"id": id, "name": id, "currency": "USD", "currency_decimals": 2,
			"price_adjustment_percent": percent, "include_compare_at_price": true,
			"selection": "all", "product_ids": []int64{}, "market_ids": []string{}}
	}
	admin("PUT", "catalogs", map[string]any{"expected_version": current.Version,
		"catalogs": []any{catalog("base", -10), catalog("trade", -30), catalog("alternate", -30)}}, nil)
}

func assignTradeCatalog(t *testing.T, admin func(string, string, any, any), id, revision string) string {
	t.Helper()
	const path = "catalogs/trade/company-locations"
	var page struct {
		Version string
		Nodes   []struct {
			ID, Revision string
			CatalogIDs   []string `json:"catalog_ids"`
		}
	}
	admin("GET", path, nil, &page)
	change := map[string]any{"id": id, "revision": revision, "assigned": true}
	admin("PUT", path, map[string]any{"expected_version": page.Version, "changes": []any{change}}, nil)
	admin("GET", path+"?assigned_only=true", nil, &page)
	if len(page.Nodes) != 1 || page.Nodes[0].ID != id || page.Nodes[0].Revision == revision ||
		!slices.Equal(page.Nodes[0].CatalogIDs, []string{"base", "trade"}) {
		t.Fatalf("expected a second catalog on the existing location, got %+v", page)
	}
	return page.Nodes[0].Revision
}
