package publicapi_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"tabcommerce.io/api/internal/modules/discounts"
)

func TestSimulationReadsGiftOffersAndSharedStock(t *testing.T) {
	h := newPublicHarness(t, nil)
	_, err := h.db.Exec(t.Context(), `
 INSERT INTO commerce.store_settings(currency,price_decimals,manage_stock_enabled) VALUES ('USD',2,true);
 INSERT INTO store_markets(markets) VALUES ('[{"id":"us","primary":true,"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none"},{"id":"fr","parent_id":"us","countries":["FR"],"currency":"EUR","currency_decimals":2,"rate":"0.5","rounding":"none","inheritance":{"catalogs":"inherit"}}]');
 INSERT INTO commerce.products(id,title,slug,product_kind,status,online_store,manage_stock) VALUES (710,'Gift','gift','variable','active',true,true);
 INSERT INTO commerce.product_variants(id,product_id,title,regular_price,sale_price,status) VALUES (711,710,'Small',5,3,'publish'),(712,710,'Large',4,NULL,'publish');
 INSERT INTO commerce.stock_locations(location_id,rank,active,fulfills_online) VALUES (11,11,true,true);
 INSERT INTO commerce.stock_owners(owner_id) VALUES(710);
 INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(710,11,7);
 INSERT INTO commerce.stock_holds(owner_id,location_id,quantity,expires_at) VALUES(710,11,1,now()+interval '1 hour');
 `)
	if err != nil {
		t.Fatal(err)
	}
	// Two paid units and one outstanding hold leave four units for both gifts together.
	const request = `{%s"cart":{"currency":"%s","lines":[{"variant":711,"quantity":2,"base_minor":600}]%s},"rules":[
 {"id":1,"revision":1,"method":"automatic","combinable":true,"definition":{"version":2,"action":{"kind":"gift_loop","gift_variant":711,"buy":1,"get":3,"max_uses":1}}},
 {"id":2,"revision":1,"method":"automatic","combinable":true,"definition":{"version":2,"action":{"kind":"gift_loop","gift_variant":712,"buy":1,"get":3,"max_uses":1}}}]}`
	token := h.token("discounts.read")
	quote := func(market, currency, facts string) discounts.SimulationQuote {
		t.Helper()
		r := h.call("POST", "/discount-rules/simulate", fmt.Sprintf(request, market, currency, facts), token)
		var body struct {
			Data discounts.SimulationQuote `json:"data"`
		}
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &body) != nil {
			t.Fatalf("quote %d: %s", r.Code, r.Body)
		}
		return body.Data
	}
	q := quote("", "USD", "")
	if q.TotalMinor != 1300 || q.Shortfalls[2] != 2 || len(q.Cart.Lines) != 3 {
		t.Fatalf("catalog quote %+v", q)
	}
	wantFacts := []discounts.SimulationQuotedGift{
		{Variant: 711, UnitMinor: 300, Available: 4, OwnerID: 710},
		{Variant: 712, UnitMinor: 400, Available: 4, OwnerID: 710},
	}
	if !slices.Equal(q.Cart.ActionFacts.Gifts, wantFacts) {
		t.Fatalf("gift facts %+v, want %+v", q.Cart.ActionFacts.Gifts, wantFacts)
	}
	q = quote("", "USD", `,"action_facts":{"gifts":[{"variant":711,"unit_minor":0},{"variant":712,"available":0}]}`)
	wantFacts[0].UnitMinor = 0
	wantFacts[1].Available = 0
	if !slices.Equal(q.Cart.ActionFacts.Gifts, wantFacts) || q.TotalMinor != 0 || q.Shortfalls[2] != 3 || len(q.GiftLines) != 1 {
		t.Fatalf("partial overrides %+v", q)
	}
	r := h.call("POST", "/discount-rules/simulate", fmt.Sprintf(request, "", "EUR", ""), token)
	if r.Code != 422 || !strings.Contains(r.Body.String(), "market_id") {
		t.Fatalf("currency mismatch %d %s", r.Code, r.Body)
	}
	q = quote(`"market_id":"fr",`, "EUR", "")
	if q.TotalMinor != 650 || q.Shortfalls[2] != 2 {
		t.Fatalf("market quote %+v", q)
	}
	q = quote("", "EUR", `,"action_facts":{"gifts":[{"variant":711,"unit_minor":2},{"variant":712,"unit_minor":1}]}`)
	if q.TotalMinor != 7 || q.Shortfalls[2] != 2 {
		t.Fatalf("explicit prices with shared real stock %+v", q)
	}
	q = quote("", "EUR", `,"action_facts":{"gifts":[{"variant":711,"unit_minor":2,"available":4},{"variant":712,"unit_minor":1,"available":4}]}`)
	if q.TotalMinor != 7 || q.Shortfalls[2] != 2 || q.Cart.ActionFacts.Gifts[0].OwnerID != 710 || q.Cart.ActionFacts.Gifts[1].OwnerID != 710 {
		t.Fatalf("shared hypothetical balance %+v", q)
	}
	q = quote("", "EUR", `,"action_facts":{"gifts":[{"variant":711,"unit_minor":2,"available":1},{"variant":712,"unit_minor":0,"available":0}]}`)
	if q.TotalMinor != 2 || q.Shortfalls[1] != 2 || q.Shortfalls[2] != 3 {
		t.Fatalf("hypothetical quote %+v", q)
	}
	// A hidden variant cannot acquire a zero-priced offer merely by overriding its surplus.
	if _, err := h.db.Exec(t.Context(), `UPDATE commerce.product_variants SET status='private' WHERE id=712`); err != nil {
		t.Fatal(err)
	}
	q = quote("", "USD", "")
	if q.Cart.ActionFacts.Gifts[1].Available != 0 || q.Shortfalls[2] != 3 {
		t.Fatalf("hidden gift %+v", q)
	}
	r = h.call("POST", "/discount-rules/simulate", fmt.Sprintf(request, "", "USD", `,"action_facts":{"gifts":[{"variant":712,"available":3}]}`), token)
	if r.Code != 422 || !strings.Contains(r.Body.String(), "unit_minor") {
		t.Fatalf("unpriced stock override %d %s", r.Code, r.Body)
	}
	var balance int
	if err := h.db.QueryRow(t.Context(), `SELECT quantity FROM commerce.stock_balances WHERE owner_id=710 AND location_id=11`).Scan(&balance); err != nil || balance != 7 {
		t.Fatalf("stock balance after preview %d (%v)", balance, err)
	}

}
