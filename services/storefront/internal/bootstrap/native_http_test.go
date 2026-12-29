package bootstrap

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/domain/downloads"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/svc"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

// shopper is one browser on the composed Storefront: it keeps cookies between
// requests and sends writes from the store's own origin.
type shopper struct {
	t       *testing.T
	router  http.Handler
	host    string
	cookies map[string]string
}

func (s *shopper) send(method, path, body, proof string) *httptest.ResponseRecorder {
	s.t.Helper()
	req := httptest.NewRequest(method, "http://"+s.host+path, strings.NewReader(body))
	req.RemoteAddr = "192.0.2.7:40000"
	if method != http.MethodGet {
		req.Header.Set("Origin", "http://"+s.host)
		req.Header.Set("Content-Type", "application/json")
	}
	if proof != "" {
		req.Header.Set("X-Merqa-PoW-Proof", proof)
	}
	for name, value := range s.cookies {
		req.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 || c.Value == "" {
			delete(s.cookies, c.Name)
		} else {
			s.cookies[c.Name] = c.Value
		}
	}
	return w
}

// data sends a request that must answer 200 and decodes the envelope's data.
func (s *shopper) data(method, path, body, proof string, into any) {
	s.t.Helper()
	w := s.send(method, path, body, proof)
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &envelope) != nil || json.Unmarshal(envelope.Data, into) != nil {
		s.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
	}
}

func (s *shopper) page(path string, status int) string {
	s.t.Helper()
	w := s.send(http.MethodGet, path, "", "")
	if w.Code != status {
		s.t.Fatalf("GET %s: %d, want %d", path, w.Code, status)
	}
	return w.Body.String()
}

// The composed Storefront serves a store from its own tables alone: pages in
// every market, the sitemap, the cart, a checkout that writes the order with
// its stock, the receipt, and the account of the customer who signs in.
func TestStoreSellsFromItsOwnTablesOverHTTP(t *testing.T) {
	t.Setenv("ASSETS_DIR", t.TempDir()+"/assets")
	t.Setenv("EDGE_ORIGIN_SECRET", "")
	db := pgtest.Pool(t)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	host := "shop-" + uuid.NewString()[:8] + ".test"
	id, _ := seedStore(t, db, host, "Atelier Shop")
	store := nativefixture.Store{T: t, DB: db, ID: id}
	store.Markets(nativefixture.USMarket)
	store.FlatShipping("us", "Standard", "5")
	store.Gateways("cod")
	store.Exec(`INSERT INTO commerce.store_settings(checkout_settings) VALUES ('{"checkout":{"registration_account":"yes"}}')`)
	tee := store.Product("Linen Tee", "linen-tee", "10")
	store.TrackProduct(tee, 3)
	const guide = "%PDF-1.4\nfixture\n%%EOF"
	asset, err := downloads.Upload(t.Context(), db, uuid.New(), "Guide.pdf", strings.NewReader(guide), int64(len(guide)))
	if err != nil {
		t.Fatal(err)
	}
	store.Exec("INSERT INTO commerce.digital_product_offers(product_id,max_downloads) VALUES($1,1)", tee)
	store.Exec("INSERT INTO commerce.digital_product_files(product_id,position,file_id) VALUES($1,1,$2::uuid)", tee, asset.ID)
	shirt := store.Variable("Oxford Shirt", "oxford-shirt", "Size", "Compact", "Roomy")
	published := store.Variant(shirt, "Compact", "12", "publish")
	hidden := store.Variant(shirt, "Roomy", "12", "private")
	draft := store.Product("Unreleased Coat", "unreleased-coat", "90")
	store.Exec(`UPDATE commerce.products SET status = 'draft' WHERE id = $1`, draft)

	// The mailer the sign-in code is handed to; nothing else leaves the process.
	var mu sync.Mutex
	codes := map[string]string{}
	mailer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var letter struct{ Email, Code string }
		_ = json.NewDecoder(r.Body).Decode(&letter)
		mu.Lock()
		codes[letter.Email] = letter.Code
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(mailer.Close)
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", PreviewDomain: "preview.test", AdminOrigin: "https://admin.test",
		CustomerCodeAPIOrigin: mailer.URL, CustomerCodeMailKey: strings.Repeat("ab", 32)},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), DB: db, Now: time.Now, SealingKey: key}
	s := &shopper{t: t, router: withTestWorker(t, NewRouter(sc, NewModules(sc))), host: host, cookies: map[string]string{}}

	// Pages.
	store.Exec(`INSERT INTO commerce.content_entries(kind,title,slug,status,body_html) VALUES ('page','Our story','our-story','publish','<p>Our story</p>')`)
	if body := s.page("/pages/our-story", 200); !strings.Contains(body, "Our story") {
		t.Fatal("missing published page")
	}
	s.page("/fr/pages/our-story", 200)
	for _, path := range []string{"/our-story", "/our-story/", "/fr/our-story", "/blogs/our-story", "/pages/our-story/", "/product/linen-tee", "/shop", "/products/linen-tee/", "/collections/all/page/2", "/my-account/", "/checkout/order-received/7/?key=order_key"} {
		s.page(path, 404)
	}

	if body := s.page("/products/linen-tee", 200); !strings.Contains(body, "Linen Tee") || !strings.Contains(body, "Atelier Shop") {
		t.Fatal("the product page does not show the store's product")
	}
	if body := s.page("/products/oxford-shirt", 200); !strings.Contains(body, "Compact") || strings.Contains(body, "Roomy") {
		t.Fatal("the product page must show the published variant and never the private one")
	}
	s.page("/fr/products/linen-tee", 200)
	s.page("/collections/all", 200)
	s.page("/products/unreleased-coat", 404)
	s.page("/products/nothing-here", 404)
	if body := s.page("/robots.txt", 200); !strings.Contains(body, "Sitemap: http://"+host+"/sitemap.xml") {
		t.Fatalf("robots.txt: %s", body)
	}
	index := s.page("/sitemap.xml", 200)
	if !strings.Contains(index, "sitemap_products_1.xml") {
		t.Fatalf("sitemap index: %s", index)
	}
	for _, prefix := range []string{"", "/fr"} {
		body := s.page(prefix+"/sitemap_products_1.xml", 200)
		var sitemap struct {
			Locations []string `xml:"url>loc"`
		}
		if err := xml.Unmarshal([]byte(body), &sitemap); err != nil || len(sitemap.Locations) != 2 {
			t.Fatalf("products sitemap: %v %s", err, body)
		}
		for _, loc := range sitemap.Locations {
			path, ok := strings.CutPrefix(loc, "http://"+host)
			if !ok || !strings.HasPrefix(path, prefix+"/products/") {
				t.Fatalf("unexpected product URL %s", loc)
			}
			html := s.page(path, 200)
			if strings.Count(html, `rel="canonical"`) != 1 || !strings.Contains(html, `rel="canonical" href="`+loc+`"`) {
				t.Errorf("%s is not self-canonical", loc)
			}
		}
	}
	var listing struct {
		Products []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"products"`
	}
	const products = "/api/storefront/v1/products/query"
	if w := s.send("POST", products, `{"sort":"title-ascending","first":10}`, ""); w.Code != 400 || !strings.Contains(w.Body.String(), "merqa_bad_cursor") {
		t.Fatalf("sort with cursor: %d %s", w.Code, w.Body)
	}
	s.data("POST", products, `{"sort":"title-ascending","per_page":10}`, "", &listing)
	if len(listing.Products) != 2 || listing.Products[0].Title != "Linen Tee" || listing.Products[1].Title != "Oxford Shirt" {
		t.Fatalf("product query: %+v", listing)
	}
	store.Exec(`UPDATE commerce.products SET sku='OXFORD-01',short_description='Cotton' WHERE id=$1`, shirt)
	store.Exec(`UPDATE commerce.product_variants SET sku='BLUE-01' WHERE id=$1`, published)
	store.Exec(`UPDATE commerce.product_variants SET sku='SECRET-01' WHERE id=$1`, hidden)
	for _, term := range []string{"shi", "SHIRT", "oxford sh", "blue-0", "oxford-0"} {
		s.data("POST", products, fmt.Sprintf(`{"search":%q,"prefix":true}`, term), "", &listing)
		if len(listing.Products) != 1 || listing.Products[0].Title != "Oxford Shirt" {
			t.Errorf("suggestions for %q: %+v", term, listing.Products)
		}
	}
	for _, term := range []string{"hirt", "cotton", "secret", "coat", "%_"} {
		s.data("POST", products, fmt.Sprintf(`{"search":%q,"prefix":true}`, term), "", &listing)
		if len(listing.Products) != 0 {
			t.Errorf("unexpected suggestions for %q: %+v", term, listing.Products)
		}
	}
	var first struct {
		PageInfo struct {
			EndCursor string `json:"end_cursor"`
		} `json:"page_info"`
	}
	s.data("POST", products, `{"first":1}`, "", &first)
	if first.PageInfo.EndCursor == "" {
		t.Fatal("no continuation cursor for the second product")
	}
	s.data("POST", products, `{"first":1,"after":"`+first.PageInfo.EndCursor+`"}`, "", &listing)
	if len(listing.Products) != 1 {
		t.Fatal("expected one product after the first")
	}

	// Sign in with the mailed code.
	proof := func(action string) string {
		t.Helper()
		w := s.send("POST", "/__merqa/challenge/"+action, "", "")
		if w.Code != 200 {
			t.Fatalf("challenge %s: %d %s", action, w.Code, w.Body)
		}
		return solveProof(t, w.Body)
	}
	if w := s.send("POST", "/api/storefront/v1/account/code", `{"email":"ada@example.test"}`, proof("account_code")); w.Code != 200 {
		t.Fatalf("code: %d %s", w.Code, w.Body)
	}
	mu.Lock()
	code := codes["ada@example.test"]
	mu.Unlock()
	var account struct {
		Customer *struct {
			Email string `json:"email"`
		} `json:"customer"`
	}
	s.data("POST", "/api/storefront/v1/account/sign-in", `{"email":"ada@example.test","code":"`+code+`"}`, proof("sign_in"), &account)
	if account.Customer == nil || account.Customer.Email != "ada@example.test" || s.cookies["merqa_customer"] == "" {
		t.Fatalf("sign-in: %+v %v", account, s.cookies)
	}

	// Cart and checkout.
	var cart struct {
		Total int64 `json:"total"`
		Items []struct {
			ID       int64 `json:"id"`
			Quantity int   `json:"quantity"`
		} `json:"items"`
	}
	if w := s.send("POST", "/api/storefront/v1/cart/items", fmt.Sprintf(`{"id":%d,"quantity":1}`, hidden), ""); w.Code != 404 {
		t.Fatalf("a private variant was added to the cart: %d %s", w.Code, w.Body)
	}
	s.data("POST", "/api/storefront/v1/cart/items", fmt.Sprintf(`{"id":%d,"quantity":2}`, tee), "", &cart)
	if len(cart.Items) != 1 || cart.Items[0].Quantity != 2 || s.cookies["merqa_cart"] == "" {
		t.Fatalf("cart: %+v", cart)
	}
	if body := s.page("/checkout", 200); !strings.Contains(body, "Atelier Shop") {
		t.Fatal("the checkout page does not carry the store's name")
	}
	home := map[string]any{"email": "ada@example.test", "first_name": "Ada", "last_name": "Lovelace", "address_1": "1 Main St", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}
	addresses, _ := json.Marshal(map[string]any{"billing_address": home, "shipping_address": home})
	var checkout struct {
		Cart struct {
			Total int64 `json:"total"`
		} `json:"cart"`
	}
	s.data("PUT", "/api/storefront/v1/checkout/customer", string(addresses), "", &checkout)
	if checkout.Cart.Total != 2500 {
		t.Fatalf("checkout total: %d, want 2500", checkout.Cart.Total)
	}
	order, _ := json.Marshal(map[string]any{"billing_address": home, "shipping_address": home, "payment_method": "cod", "expected_total": checkout.Cart.Total})
	var placed struct {
		Order struct {
			Number      string `json:"number"`
			ReceivedURL string `json:"received_url"`
		} `json:"order"`
	}
	s.data("POST", "/api/storefront/v1/checkout", string(order), "", &placed)
	received, err := url.Parse(placed.Order.ReceivedURL)
	if err != nil || placed.Order.Number == "" || received.Query().Get("key") == "" {
		t.Fatalf("placed: %+v", placed)
	}
	if left := store.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id = $1`, tee); left != 1 {
		t.Fatalf("stock after the order: %d, want 1", left)
	}
	if moved := store.Count(`SELECT count(*) FROM commerce.stock_movements WHERE owner_id = $1`, tee); moved != 1 {
		t.Fatalf("stock movements: %d, want 1", moved)
	}
	if body := s.page(received.RequestURI(), 200); !strings.Contains(body, "Atelier Shop") {
		t.Fatal("the order confirmation page does not carry the store's name")
	}
	var receipt struct {
		State string `json:"state"`
		Order *struct {
			Number string `json:"number"`
		} `json:"order"`
	}
	s.data("POST", "/api/storefront/v1/orders/receipt", `{"key":"`+received.Query().Get("key")+`"}`, "", &receipt)
	if receipt.State != "order" || receipt.Order == nil || receipt.Order.Number != placed.Order.Number {
		t.Fatalf("receipt: %+v, want order %s", receipt, placed.Order.Number)
	}

	var grants []struct{ ID, Proof, Status string }
	keyBody := `{"key":"` + received.Query().Get("key") + `"}`
	s.data("POST", "/api/storefront/v1/account/downloads", keyBody, "", &grants)
	if len(grants) != 1 || grants[0].Proof != "" || grants[0].Status != "pending" {
		t.Fatalf("premature delivery %+v", grants)
	}
	store.Exec("UPDATE commerce.orders SET paid_at=now(),funds_state='paid',order_state='processing' WHERE number=$1", placed.Order.Number)
	s.data("POST", "/api/storefront/v1/account/downloads", keyBody, "", &grants)
	if len(grants) != 1 || grants[0].Proof == "" {
		t.Fatal("missing delivery")
	}
	attempt := uuid.NewString()
	transfer := func(id string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"grant": id, "proof": grants[0].Proof, "attempt": attempt})
		return s.send("POST", "/api/storefront/v1/downloads", string(body), "")
	}
	if got := transfer(uuid.NewString()); got.Code != 404 {
		t.Fatalf("different grant %d", got.Code)
	}
	for range 2 {
		got := transfer(grants[0].ID)
		if got.Code != 200 || got.Body.String() != guide || !strings.Contains(got.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("file response %d %s", got.Code, got.Body)
		}
	}
	if store.Count("SELECT count(*) FROM commerce.download_events WHERE kind='sent' AND ip='192.0.2.7'") != 1 {
		t.Fatal("missing transfer audit")
	}
	store.Exec("UPDATE commerce.orders SET funds_state='refunded' WHERE number=$1", placed.Order.Number)
	if got := transfer(grants[0].ID); got.Code != 404 {
		t.Fatalf("refunded %d", got.Code)
	}
	// The account shows the order to its customer, and to nobody else.
	var history struct {
		Orders []struct {
			ID     string `json:"id"`
			Number string `json:"number"`
		} `json:"orders"`
	}
	s.data("GET", "/api/storefront/v1/account/orders", "", "", &history)
	if len(history.Orders) != 1 || history.Orders[0].Number != placed.Order.Number {
		t.Fatalf("order history: %+v", history)
	}
	s.page("/account", 200)
	guest := &shopper{t: t, router: s.router, host: host, cookies: map[string]string{}}
	if w := guest.send("GET", "/api/storefront/v1/account/orders", "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("a guest read the order history: %d %s", w.Code, w.Body)
	}
	t.Run("Company purchase", func(t *testing.T) { testCompanyPurchase(t, s, guest, store) })
}

func TestStarterStoreCDNCacheHeaders(t *testing.T) {
	db := pgtest.Pool(t)
	host := "cache.test"
	id, _ := seedStore(t, db, host, "Cache Shop")
	store := nativefixture.Store{T: t, DB: db, ID: id}
	store.Product("Linen Tee", "linen-tee", "10")
	store.Exec("INSERT INTO commerce.collections(title,slug,mode,storefront_visible) VALUES('Summer','summer','manual',true)")
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", PreviewDomain: "preview.test"}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), DB: db, Now: time.Now}
	router := withTestWorker(t, NewRouter(sc, NewModules(sc)))
	const public = "public, max-age=0, s-maxage=3600, stale-while-revalidate=60"
	for _, tc := range []struct{ path, cookie, want string }{
		{"/", "", public},
		{"/products/linen-tee", "", public},
		{"/collections/summer", "", public},
		{"/collections/summer?sections=header", "", public},
		{"/collections/all?sort_by=price-ascending", "", "no-store"},
		{"/search?q=linen", "", "no-store"},
		{"/products/linen-tee", "merqa_cart=shopper", "private, no-store"},
	} {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+tc.path, nil)
		if tc.cookie != "" {
			req.Header.Set("Cookie", tc.cookie)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if got := rec.Result().Header.Get("Cache-Control"); rec.Code != http.StatusOK || got != tc.want {
			t.Errorf("GET %s (cookie %q): status %d, Cache-Control %q, want 200 %q", tc.path, tc.cookie, rec.Code, got, tc.want)
		}
	}
}
