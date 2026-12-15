package publicapi_test

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"testing"

	"tabcommerce.io/api/internal/modules/stores"
)

func TestPublicShopReturnsAllowlistedFields(t *testing.T) {
	h := newPublicHarness(t, nil)
	h.shop = stores.PublicShop{Name: "Atelier", Email: "hello@atelier.test", Currency: "JPY", Timezone: "Asia/Tokyo", Country: "JP", ShipFromCountry: "KR"}

	// Any valid credential may read it, whatever its scopes.
	token := h.token("inventory.read")
	w := h.call("GET", "/shop", "", token)
	if w.Code != 200 {
		t.Fatalf("shop: %d %s", w.Code, w.Body.String())
	}
	var body struct {
		Data map[string]any `json:"data"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &body); e != nil {
		t.Fatal(e)
	}
	keys := make([]string, 0, len(body.Data))
	for k := range body.Data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if strings.Join(keys, ",") != "capabilities,country,currency,email,name,price_decimals,ship_from_country,timezone,weight_unit" {
		t.Errorf("shop fields: %v", keys)
	}
	if body.Data["name"] != "Atelier" || body.Data["currency"] != "JPY" || body.Data["price_decimals"] != float64(0) || body.Data["timezone"] != "Asia/Tokyo" || body.Data["country"] != "JP" || body.Data["ship_from_country"] != "KR" {
		t.Errorf("shop values: %+v", body.Data)
	}
	if got, _ := json.Marshal(body.Data["capabilities"]); string(got) != `["products","inventory","collections"]` {
		t.Errorf("capabilities: %s", got)
	}
	for _, leak := range []string{"wp-admin", "shop.example", "acct_secret", "bridge_version", "2.0.0", "woocommerce", "store_id"} {
		if strings.Contains(w.Body.String(), leak) {
			t.Errorf("shop leaked %q: %s", leak, w.Body.String())
		}
	}
	if w := h.call("GET", "/shop", "", ""); w.Code != 401 {
		t.Errorf("shop without a credential = %d", w.Code)
	}
	// A Bridge without versioned discount writes: the capability is absent, not guessed.
	h.shop.Timezone, h.shop.Country, h.shop.ShipFromCountry = "", "", ""
	w = h.call("GET", "/shop", "", token)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"capabilities":["products","inventory","collections"]`) || !strings.Contains(w.Body.String(), `"timezone":""`) || !strings.Contains(w.Body.String(), `"country":""`) || !strings.Contains(w.Body.String(), `"ship_from_country":""`) {
		t.Errorf("shop on an older Bridge: %d %s", w.Code, w.Body.String())
	}
}

// public-admin-api.md "Shop and capabilities": the store's sender email (the
// Shippo app's label sender email), empty when the Bridge reports none.
func TestShopReturnsTheStoreEmail(t *testing.T) {
	h := newPublicHarness(t, nil)
	h.shop = stores.PublicShop{Name: "Atelier", Email: "hello@atelier.test", Currency: "JPY", Timezone: "Asia/Tokyo", Country: "JP", ShipFromCountry: "KR"}

	token := h.token("inventory.read")
	if w := h.call("GET", "/shop", "", token); w.Code != 200 || !strings.Contains(w.Body.String(), `"email":"hello@atelier.test"`) {
		t.Fatalf("shop email: %d %s", w.Code, w.Body.String())
	}
	h.shop.Email = ""
	if w := h.call("GET", "/shop", "", token); w.Code != 200 || !strings.Contains(w.Body.String(), `"email":""`) {
		t.Errorf("shop without an email: %d %s", w.Code, w.Body.String())
	}
}

func TestPublicProductsByIDs(t *testing.T) {
	h := newPublicHarness(t, nil)
	_, err := h.db.Exec(t.Context(), `INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(7,'Mug','mug','simple','active'), (11,'Saucer','saucer','simple','draft')`)
	if err != nil {
		t.Fatal(err)
	}
	token := h.token("products.read")
	w := h.call("GET", "/products?ids=7,9,7", "", token)
	if w.Code != 200 || strings.Count(w.Body.String(), `"id":7`) != 1 || strings.Contains(w.Body.String(), `"id":11`) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		path string
		want bool
	}{{"/products?ids=7&q=mug&lifecycle=active", true}, {"/products?ids=7&q=other&lifecycle=active", false}, {"/products?ids=7&q=mug&lifecycle=draft", false}} {
		w = h.call("GET", tc.path, "", token)
		if w.Code != 200 || strings.Contains(w.Body.String(), `"id":7`) != tc.want {
			t.Fatal(tc, w.Body.String())
		}
	}
	w = h.call("GET", "/products?per_page=5", "", token)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":11`) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, bad := range []string{"0", "-3", "abc", "7,,9", "7,x", "1.5", strings.Join(uniqueIDs(101), ",")} {
		if w := h.call("GET", "/products?ids="+bad, "", token); w.Code != 422 {
			t.Errorf("ids=%s = %d %s", bad, w.Code, w.Body.String())
		}
	}
	if w := h.call("GET", "/products?ids="+strings.Join(uniqueIDs(100), ","), "", token); w.Code != 200 {
		t.Errorf("100 ids = %d", w.Code)
	}
	if w := h.call("GET", "/products?ids=7", "", h.token("discounts.read")); w.Code != 403 {
		t.Errorf("product lookup without products.read = %d", w.Code)
	}
}

func uniqueIDs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = strconv.Itoa(i + 1)
	}
	return out
}
