package cart

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	cartmodule "tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

// api is the cart API of a store on shop.test that sells to the United States
// in USD and to France in EUR at half the rate, ships at a flat 5.00 and takes
// cash on delivery. The store's own tables are all it reads.
type api struct {
	nativefixture.Store
	router http.Handler
}

func newAPI(t *testing.T) api {
	t.Helper()
	return newAPIWithCustomer(t, nil)
}

func newAPIWithCustomer(t *testing.T, customer func(context.Context, uuid.UUID, string) (cartmodule.Customer, error)) api {
	t.Helper()
	s := nativefixture.New(t, pgtest.Pool(t))
	s.Markets(nativefixture.USMarket)
	s.FlatShipping("us", "Standard", "5")
	s.Gateways("cod")
	service := cartmodule.New(cartmodule.Deps{DB: s.DB, Customer: customer,
		Host: func(_ context.Context, host string) (uuid.UUID, error) {
			if host != "shop.test" {
				return uuid.Nil, sites.ErrUnknownHost
			}
			return s.ID, nil
		},
		Markets: func(context.Context, uuid.UUID) (*data.MarketDirectory, error) {
			return markets.BuildDirectory([]byte(nativefixture.USMarket))
		}})
	r := chi.NewRouter()
	Register(r, service, slog.New(slog.NewTextHandler(io.Discard, nil)), true, "", false)
	return api{Store: s, router: r}
}

// browser keeps the cart cookie between requests, as a shopper's browser does.
type browser struct {
	api    api
	cookie *http.Cookie
	// agent and cookies are the browser's own user agent and its other cookies (consent, Meta).
	agent   string
	cookies []*http.Cookie
}

type answer struct {
	Code int
	Raw  string
	Data json.RawMessage `json:"data"`
	Err  struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (b *browser) do(t *testing.T, method, path, body string) answer {
	t.Helper()
	req := httptest.NewRequest(method, "https://shop.test"+path, strings.NewReader(body))
	if method != http.MethodGet {
		req.Header.Set("Origin", "https://shop.test")
		req.Header.Set("Content-Type", "application/json")
	}
	if b.cookie != nil {
		req.AddCookie(b.cookie)
	}
	for _, c := range b.cookies {
		req.AddCookie(c)
	}
	if b.agent != "" {
		req.Header.Set("User-Agent", b.agent)
	}
	w := httptest.NewRecorder()
	b.api.router.ServeHTTP(w, req)
	if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") && !strings.HasSuffix(path, "/form") {
		t.Errorf("%s %s can be cached: %q", method, path, w.Header().Get("Cache-Control"))
	}
	for _, c := range w.Result().Cookies() {
		if c.Name != "__Host-merqa_cart" {
			continue
		}
		if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Domain != "" {
			t.Fatalf("unsafe cart cookie: %v", c)
		}
		if c.Value != "" && strings.Contains(w.Body.String(), c.Value) {
			t.Fatal("the cart token reached the response body")
		}
		b.cookie = c
		if c.MaxAge < 0 {
			b.cookie = nil
		}
	}
	out := answer{Code: w.Code, Raw: w.Body.String()}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

func (b *browser) cart(t *testing.T, method, path, body string) storeapi.Cart {
	t.Helper()
	got := b.do(t, method, path, body)
	var c storeapi.Cart
	if got.Code != http.StatusOK || json.Unmarshal(got.Data, &c) != nil {
		t.Fatalf("%s %s: %d %s", method, path, got.Code, got.Raw)
	}
	return c
}

func (b *browser) refused(t *testing.T, method, path, body string, status int, code string) {
	t.Helper()
	if got := b.do(t, method, path, body); got.Code != status || (code != "" && got.Err.Code != code) || got.Err.Message == "" {
		t.Errorf("%s %s %.80s: %d %s, want %d %s", method, path, body, got.Code, got.Raw, status, code)
	}
}

func TestCartIsolationCookiesAndOrigin(t *testing.T) {
	a := newAPI(t)
	tee := a.Product("Tee", "tee", "10")
	add := fmt.Sprintf(`{"id":%d,"quantity":2}`, tee)
	for _, tc := range []struct {
		method, host, origin, fetch, body string
		want                              int
	}{
		{"GET", "missing.test", "", "", "", 404},
		{"POST", "shop.test", "https://evil.test", "", add, 403},
		{"POST", "shop.test", "", "", add, 403},
		{"GET", "shop.test", "", "cross-site", "", 403},
		{"POST", "shop.test", "https://shop.test", "", fmt.Sprintf(`{"id":%d,"quantity":0}`, tee), 422},
	} {
		path := "/api/storefront/v1/cart"
		if tc.method == "POST" {
			path += "/items"
		}
		req := httptest.NewRequest(tc.method, "https://"+tc.host+path, strings.NewReader(tc.body))
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Sec-Fetch-Site", tc.fetch)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		a.router.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("%s %s %q: %d %s", tc.method, tc.host, tc.origin, w.Code, w.Body.String())
		}
	}
	if n := a.Count(`SELECT count(*) FROM commerce.checkout_cart_commits`); n != 0 {
		t.Fatalf("a refused request wrote %d carts", n)
	}

	// Each browser has its own cart; a cart follows only its cookie.
	ann, bob := &browser{api: a}, &browser{api: a}
	if c := ann.cart(t, "POST", "/api/storefront/v1/cart/items", add); len(c.Items) != 1 || c.Subtotal != 2000 || ann.cookie == nil {
		t.Fatalf("add: %+v", c)
	}
	if c := bob.cart(t, "GET", "/api/storefront/v1/cart", ""); len(c.Items) != 0 || c.Total != 0 {
		t.Fatalf("another browser sees the cart: %+v", c)
	}
	if c := ann.cart(t, "GET", "/api/storefront/v1/cart", ""); len(c.Items) != 1 || c.Items[0].ID != tee || c.Items[0].Quantity != 2 || c.Currency != "USD" {
		t.Fatalf("the cart did not come back: %+v", c)
	}
}

func TestCartLinesChangeByKeyInTheChosenMarket(t *testing.T) {
	a := newAPI(t)
	tee := a.Product("Tee", "tee", "10")
	b := &browser{api: a}
	c := b.cart(t, "POST", "/api/storefront/v1/cart/items", fmt.Sprintf(`{"id":%d,"quantity":1,"properties":{"Gift message":"Happy birthday"}}`, tee))
	if len(c.Items) != 1 || len(c.Items[0].Properties) != 1 || c.Items[0].Properties[0] != (storeapi.LineItemProperty{Name: "Gift message", Value: "Happy birthday"}) {
		t.Fatalf("properties were not kept with the line: %+v", c.Items)
	}
	key := c.Items[0].Key
	// The French market sells the same line in EUR at half the rate.
	c = b.cart(t, "PUT", "/api/storefront/v1/cart/items/"+key+"?market=fr&locale=fr_FR", `{"quantity":3}`)
	if len(c.Items) != 1 || c.Items[0].Quantity != 3 || c.Currency != "EUR" || c.Subtotal != 1500 {
		t.Fatalf("market cart: %+v", c)
	}
	if c = b.cart(t, "GET", "/api/storefront/v1/cart", ""); c.Currency != "USD" || c.Subtotal != 3000 {
		t.Fatalf("primary market cart: %+v", c)
	}
	b.refused(t, "GET", "/api/storefront/v1/cart?market=nowhere&locale=xx_XX", "", 400, "")
	b.refused(t, "PUT", "/api/storefront/v1/cart/items/"+strings.Repeat("0", 32), `{"quantity":2}`, 404, "cart_item_not_found")
	b.refused(t, "PUT", "/api/storefront/v1/cart/items/not-a-key", `{"quantity":2}`, 422, "")

	// The order note is kept with the cart.
	if c = b.cart(t, "PUT", "/api/storefront/v1/cart/note", `{"note":"Ring twice"}`); c.Note != "Ring twice" {
		t.Fatalf("the cart does not return its note: %+v", c)
	}
	b.refused(t, "PUT", "/api/storefront/v1/cart/note", `{"note":"`+strings.Repeat("a", 2001)+`"}`, 422, "")
	b.refused(t, "POST", "/api/storefront/v1/cart/coupons", `{"code":"NOPE"}`, 400, "coupon_invalid")
	// A refusal is said in the language of the page it answers, the checkout's fields included.
	if got := b.do(t, "POST", "/api/storefront/v1/cart/coupons?market=fr&locale=fr_FR", `{"code":"NOPE"}`); got.Err.Code != "coupon_invalid" || got.Err.Message != "Ce code de réduction n’est pas valide." {
		t.Errorf("refusal on a French page: %s", got.Raw)
	}
	b.refused(t, "POST", "/api/storefront/v1/cart/recover", `{"id":1,"token":"`+strings.Repeat("a", 64)+`"}`, 410, "recovery_unavailable")
	if c = b.cart(t, "DELETE", "/api/storefront/v1/cart/items/"+key, ""); len(c.Items) != 0 || c.Note != "Ring twice" {
		t.Fatalf("remove: %+v", c)
	}
}

func TestReduceExcessQuantityAndRetry(t *testing.T) {
	a := newAPI(t)
	parent := a.Variable("Jar", "jar", "Size", "M", "L")
	jar := a.Variant(parent, "L", "19", "publish")
	a.TrackVariant(jar, 5)
	b := &browser{api: a}
	const items = "/api/storefront/v1/cart/items"
	add := func(n int) string { return fmt.Sprintf(`{"id":%d,"quantity":%d}`, jar, n) }
	b.refused(t, "POST", items, add(6), 409, "insufficient_stock")
	want := 0
	for _, n := range []int{2, 3} {
		want += n
		c := b.cart(t, "POST", items, add(n))
		if len(c.Items) != 1 || int(c.Items[0].Quantity) != want {
			t.Fatalf("unexpected cart after retry: %+v", c.Items)
		}
	}
	b.refused(t, "POST", items, add(1), 409, "insufficient_stock")
	b.refused(t, "POST", items, fmt.Sprintf(`{"id":%d,"quantity":1,"properties":{"Color":"Red"}}`, jar), 409, "insufficient_stock")
}

// A refused add keeps its status and a code a theme can act on: out_of_stock
// marks the variant sold out (storefront-shopping.md "Public stock").
func TestAddRefusals(t *testing.T) {
	a := newAPI(t)
	tee := a.Product("Tee", "tee", "10")
	rare := a.Product("Rare", "rare", "10")
	a.TrackProduct(rare, 1)
	gone := a.Product("Gone", "gone", "10")
	a.TrackProduct(gone, 0)
	shirt := a.Variable("Shirt", "shirt", "Size", "S", "L")
	small := a.Variant(shirt, "S", "12", "publish")
	hidden := a.Variant(shirt, "L", "12", "private")
	b := &browser{api: a}
	add := func(id int64, quantity int, extra string) string {
		return fmt.Sprintf(`{"id":%d,"quantity":%d%s}`, id, quantity, extra)
	}
	const items = "/api/storefront/v1/cart/items"
	b.refused(t, "POST", items, add(gone, 1, ""), 409, "out_of_stock")
	b.refused(t, "POST", items, add(rare, 2, ""), 409, "insufficient_stock")
	b.refused(t, "POST", items, add(1<<40, 1, ""), 404, "product_unavailable")
	// A private variant is not for sale: it answers like a variant that does not exist.
	b.refused(t, "POST", items, add(hidden, 1, ""), 404, "product_unavailable")
	b.refused(t, "POST", items, add(tee, 1, `,"customization":{"engraving":"Alice"}`), 422, "customization_unavailable")
	many := map[string]string{}
	for i := range 10 {
		many[fmt.Sprintf("Property %d", i)] = strings.Repeat("字", 250)
	}
	most, _ := json.Marshal(map[string]any{"id": tee, "quantity": 1, "properties": many})
	if c := b.cart(t, "POST", items, string(most)); len(c.Items) != 1 || len(c.Items[0].Properties) != 10 {
		t.Fatalf("the most properties a line may carry were refused: %+v", c)
	}
	many["Property 10"] = "x"
	tooMany, _ := json.Marshal(map[string]any{"id": tee, "quantity": 1, "properties": many})
	for _, bad := range []string{
		string(tooMany),
		add(tee, 1, `,"properties":{"_hidden":"x"}`),
		add(tee, 1, `,"properties":{"":"x"}`),
		add(tee, 1, `,"properties":{"`+strings.Repeat("n", 51)+`":"x"}`),
		add(tee, 1, `,"properties":{"Note":"`+strings.Repeat("v", 251)+`"}`),
		add(tee, 1, `,"properties":{"Note":1}`),
	} {
		if got := b.do(t, "POST", items, bad); got.Code < 400 || got.Code >= 500 {
			t.Errorf("%.60s: %d", bad, got.Code)
		}
	}
	if c := b.cart(t, "POST", items, add(small, 1, "")); len(c.Items) != 2 || c.Subtotal != 2200 {
		t.Fatalf("a published variant could not be added: %+v", c)
	}
	if c := b.cart(t, "POST", items, add(rare, 1, "")); len(c.Items) != 3 {
		t.Fatalf("the last one in stock could not be added: %+v", c)
	}
}

func TestCartPermalinkStartsAFreshCartAndOpensCheckout(t *testing.T) {
	a := newAPI(t)
	tee := a.Product("Tee", "tee", "10")
	gone := a.Product("Gone", "gone", "10")
	a.TrackProduct(gone, 0)
	other := &browser{api: a}
	other.cart(t, "POST", "/api/storefront/v1/cart/items", fmt.Sprintf(`{"id":%d,"quantity":5}`, tee))

	link := func(path, fetch string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "https://shop.test"+path, nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if fetch != "" {
			req.Header.Set("Sec-Fetch-Site", "cross-site")
			req.Header.Set("Sec-Fetch-Mode", fetch)
		}
		w := httptest.NewRecorder()
		a.router.ServeHTTP(w, req)
		return w
	}
	w := link(fmt.Sprintf("/cart/%d:2,%d:1?discount=SAVE10&note=Ring+twice", tee, gone), "navigate", other.cookie)
	if w.Code != 303 || w.Header().Get("Location") != "/checkout" {
		t.Fatalf("permalink: %d %q %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "__Host-merqa_cart" || cookies[0].Value == "" || cookies[0].Value == other.cookie.Value || !cookies[0].HttpOnly || !cookies[0].Secure {
		t.Fatalf("a permalink must start a cart of its own: %v", cookies)
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("headers: %v", w.Header())
	}
	fresh := &browser{api: a, cookie: cookies[0]}
	if c := fresh.cart(t, "GET", "/api/storefront/v1/cart", ""); len(c.Items) != 1 || c.Items[0].ID != tee || c.Items[0].Quantity != 2 || c.Note != "Ring twice" {
		t.Fatalf("permalink cart: %+v", c)
	}
	if c := other.cart(t, "GET", "/api/storefront/v1/cart", ""); len(c.Items) != 1 || c.Items[0].Quantity != 5 {
		t.Fatalf("the browser's own cart changed: %+v", c)
	}
	if w := link(fmt.Sprintf("/cart/%d:1?market=fr&locale=fr_FR", tee), "", nil); w.Code != 303 || w.Header().Get("Location") != "/fr/checkout" {
		t.Fatalf("market permalink: %d %q", w.Code, w.Header().Get("Location"))
	}
	for _, tc := range []struct {
		path, fetch string
		want        int
	}{
		{"/cart/0:1", "", 400},
		{"/cart/1:1000", "", 400},
		{"/cart/" + strings.TrimSuffix(strings.Repeat("1:1,", 51), ","), "", 400},
		{"/cart/1:1?discount=" + strings.Repeat("x", 101), "", 400},
		{"/cart/1:1?market=nowhere", "", 400},
		{"/cart/1:1", "cors", 403},
		{"/cart", "", 404},
	} {
		if w := link(tc.path, tc.fetch, nil); w.Code != tc.want {
			t.Errorf("%s: %d, want %d", tc.path, w.Code, tc.want)
		}
	}
	// Nothing addable: the cart page, no cookie.
	if w := link(fmt.Sprintf("/cart/%d:1", gone), "", nil); w.Code != 303 || w.Header().Get("Location") != "/cart" || len(w.Result().Cookies()) != 0 {
		t.Fatalf("sold-out permalink: %d %q %v", w.Code, w.Header().Get("Location"), w.Result().Cookies())
	}
}

var home = map[string]any{"email": "ada@example.test", "first_name": "Ada", "last_name": "Lovelace", "address_1": "1 Main St", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}

// The checkout API takes a cart to an order: the address prices delivery, the
// submitted total must be the one the shopper saw, and the receipt opens with
// the key the result's address carries.
func TestCheckoutPlacesAnOrderOverHTTP(t *testing.T) {
	a := newAPI(t)
	tee := a.Product("Tee", "tee", "10")
	a.TrackProduct(tee, 3)
	b := &browser{api: a}
	b.cart(t, "POST", "/api/storefront/v1/cart/items", fmt.Sprintf(`{"id":%d,"quantity":2}`, tee))

	if got := b.do(t, "GET", "/api/storefront/v1/checkout/form", ""); got.Code != 200 || !strings.Contains(got.Raw, `"US"`) {
		t.Fatalf("form: %d %s", got.Code, got.Raw)
	}
	addresses, _ := json.Marshal(map[string]any{"billing_address": home, "shipping_address": home})
	got := b.do(t, "PUT", "/api/storefront/v1/checkout/customer", string(addresses))
	var checkout storeapi.Checkout
	if got.Code != 200 || json.Unmarshal(got.Data, &checkout) != nil || len(checkout.ShippingPackages) != 1 || len(checkout.ShippingPackages[0].Rates) != 1 ||
		checkout.ShippingPackages[0].Rates[0].Price != 500 || checkout.Cart.Total != 2500 || len(checkout.PaymentMethods) != 1 || checkout.PaymentMethods[0] != "cod" {
		t.Fatalf("checkout: %d %s", got.Code, got.Raw)
	}
	pkg := checkout.ShippingPackages[0]
	choice, _ := json.Marshal(map[string]any{"package_id": pkg.PackageID, "rate_id": pkg.Rates[0].RateID})
	if got := b.do(t, "PUT", "/api/storefront/v1/checkout/shipping", string(choice)); got.Code != 200 {
		t.Fatalf("shipping: %d %s", got.Code, got.Raw)
	}
	b.refused(t, "PUT", "/api/storefront/v1/checkout/shipping", `{"package_id":"`+pkg.PackageID+`","rate_id":"nope"}`, 400, "invalid_shipping_rate")
	b.refused(t, "GET", "/api/storefront/v1/checkout/pickup-points?rate_id=x&postcode=1", "", 404, "pickup_rate_unavailable")

	submit := func(total int64, method string) answer {
		body, _ := json.Marshal(map[string]any{"billing_address": home, "shipping_address": home, "payment_method": method, "expected_total": total})
		return b.do(t, "POST", "/api/storefront/v1/checkout", string(body))
	}
	if got := submit(2400, "cod"); got.Code != 409 || got.Err.Code != "total_changed" {
		t.Fatalf("a stale total placed an order: %d %s", got.Code, got.Raw)
	}
	if got := submit(2500, "stripe"); got.Code != 409 || got.Err.Code != "payment_method_unavailable" {
		t.Fatalf("an unavailable payment method placed an order: %d %s", got.Code, got.Raw)
	}
	if n := a.Count(`SELECT count(*) FROM commerce.orders`); n != 0 {
		t.Fatalf("a refused checkout wrote %d orders", n)
	}
	got = submit(2500, "cod")
	var result storeapi.Result
	if got.Code != 200 || json.Unmarshal(got.Data, &result) != nil || result.Order.Number == "" || result.Order.ReceivedURL == "" {
		t.Fatalf("submit: %d %s", got.Code, got.Raw)
	}
	if strings.Contains(got.Raw, `"key"`) || b.cookie != nil {
		t.Fatalf("the placed order left its key in the body or its cart in the browser: %s %v", got.Raw, b.cookie)
	}
	if left := a.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id = $1`, tee); left != 1 {
		t.Fatalf("stock after the order: %d, want 1", left)
	}
	if n := a.Count(`SELECT count(*) FROM commerce.orders WHERE total_amount = 25`); n != 1 {
		t.Fatalf("orders at the submitted total: %d", n)
	}

	received, err := url.Parse(result.Order.ReceivedURL)
	if err != nil || received.Query().Get("key") == "" {
		t.Fatalf("received address: %q", result.Order.ReceivedURL)
	}
	key := received.Query().Get("key")
	receipt := b.do(t, "POST", "/api/storefront/v1/orders/receipt", `{"key":"`+key+`"}`)
	if receipt.Code != 200 || !strings.Contains(receipt.Raw, result.Order.Number) || !strings.Contains(receipt.Raw, "Tee") {
		t.Fatalf("receipt: %d %s", receipt.Code, receipt.Raw)
	}
	b.refused(t, "POST", "/api/storefront/v1/orders/receipt", `{"key":"wc_order_nobody"}`, 404, "")
	b.refused(t, "POST", "/api/storefront/v1/checkout", string(addresses), 422, "")
	if got := submit(2500, "cod"); got.Code != 409 || got.Err.Code != "cart_empty" {
		t.Fatalf("the emptied cart placed another order: %d %s", got.Code, got.Raw)
	}
}
