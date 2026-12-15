package discounts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	api "tabcommerce.io/api/serverruntime"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	storefront "tabcommerce.io/storefront/serverruntime"
)

// store is one running shop for the end-to-end scenarios: a pgtest clone of the final schema, the
// Admin API and the Storefront built by their server runtimes (as merqa-server builds them), and
// requests sent through their HTTP handlers. Fixtures that have no HTTP entry of their own (store
// settings, catalogue rows, tax rates) are written with SQL; everything a scenario asserts goes
// through HTTP or is read back from the database the handlers wrote.
type store struct {
	t       *testing.T
	db      *pgxpool.Pool
	dsn     string
	admin   http.Handler
	shop    http.Handler
	host    string
	session string
	ip      atomic.Int64
	tags    map[string]int64
}

func startStore(t *testing.T) *store {
	t.Helper()
	ctx := t.Context()
	db := pgtest.DB(t)
	pgtest.Store(t, db)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	s := &store{t: t, db: db, dsn: db.Config().ConnString(), host: "shop-" + uuid.NewString()[:8] + ".test", session: uuid.NewString(), tags: map[string]int64{}}
	for name, value := range map[string]string{
		"APP_ENV": "development", "ASSETS_DIR": t.TempDir(), "POSTGRES_DSN": s.dsn, "SEALING_KEY": key.Encode(),
		"STOREFRONT_SEALING_PUBLIC_KEY": key.Public().Encode(), "PREVIEW_ORIGIN": "http://{token}.preview.example.test",
		"STOREFRONT_ORIGIN": "http://{handle}.example.test", "ADMIN_ORIGIN": "http://admin.example.test",
		"ASSETS_BASE_URL": "http://assets.example.test", "PREVIEW_DOMAIN": "preview.example.test", "PUBLIC_SCHEME": "http",
		"EDGE_ORIGIN_SECRET": "", "LOG_LEVEL": "error",
	} {
		t.Setenv(name, value)
	}
	a, err := api.NewApp(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.ServiceContext.Close)
	sf, err := storefront.NewApp(ctx, "", storefront.Marketing{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sf.Close)
	s.admin = a.Server.Handler
	// Direct handler calls bypass net/http's BaseContext, which carries
	// the storefront's render pool.
	s.shop = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sf.Server.Handler.ServeHTTP(w, r.WithContext(sf.Server.BaseContext(nil)))
	})

	owner := uuid.New()
	s.exec(`INSERT INTO users(id,email,name,password_hash,email_verified_at) VALUES($1,'owner@example.test','Owner','x',now())`, owner)
	s.exec(`INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, owner)
	s.exec(`INSERT INTO sessions(token_hash,user_id,expires_at) VALUES(sha256($1::bytea),$2,now()+interval '1 day')`, s.session, owner)
	s.exec(`INSERT INTO domains (host, kind) VALUES ($1, 'custom')`, s.host)
	s.exec(`INSERT INTO commerce.store_settings(currency, price_decimals, weight_unit, base_country, prices_include_tax, tax_based_on, shipping_tax_class, manage_stock_enabled, checkout_settings)
	        VALUES ('USD', 2, 'kg', 'US', false, 'shipping', 'inherit', true, '{}')`)
	s.exec(`INSERT INTO store_markets(markets) VALUES ('[{"id":"us","name":"United States","primary":true,"active":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none","languages":["en_US"]}]'::jsonb)`)
	s.exec(`INSERT INTO shipping_options(market_id, position, enabled, title, rates) VALUES ('us', 1, true, 'Standard', '[{"id":"flat","type":"flat","cost":"0"}]')`)
	s.exec(`INSERT INTO store_gateways(scanned_at, gateways) VALUES (now(), '[{"id":"cod","title":"","enabled":true,"supported":true}]')`)
	return s
}

func (s *store) exec(sql string, args ...any) {
	s.t.Helper()
	if _, err := s.db.Exec(context.Background(), sql, args...); err != nil {
		s.t.Fatalf("%s: %v", sql, err)
	}
}

func (s *store) scalar(into any, sql string, args ...any) error {
	return s.db.QueryRow(context.Background(), sql, args...).Scan(into)
}

// product adds an active variable product with one published variant and returns the variant
// ID: carts, rules and allocations all name the variant.
func (s *store) product(title string, unitMinor int64, vendor, taxClass string, tags []string) int64 {
	s.t.Helper()
	var product, variant int64
	slug := strings.ToLower(strings.ReplaceAll(title, " ", "-"))
	if err := s.scalar(&product, `INSERT INTO commerce.products(title, slug, status, online_store, product_kind, stock_status, tax_status, tax_class, images, vendor)
	        VALUES ($1, $2, 'active', true, 'variable', 'instock', 'taxable', $3, '[]', NULLIF($4,'')) RETURNING id`, title, slug, taxClass, vendor); err != nil {
		s.t.Fatal(err)
	}
	s.exec(`SELECT commerce.replace_product_options($1,'[{"name":"Size","options":["One"]}]')`, product)
	price := fmt.Sprintf("%d.%02d", unitMinor/100, unitMinor%100)
	if err := s.scalar(&variant, `WITH v AS (INSERT INTO commerce.product_variants(product_id, title, regular_price, stock_status, position, status)
	        VALUES ($1, 'One', $2::numeric, 'instock', 1, 'publish') RETURNING id)
 INSERT INTO commerce.variant_option_values SELECT v.id,o.id,x.id FROM v CROSS JOIN commerce.product_options o JOIN commerce.product_option_values x ON x.option_id=o.id WHERE o.product_id=$1 RETURNING variant_id`, product, price); err != nil {
		s.t.Fatal(err)
	}
	for _, tag := range tags {
		id, ok := s.tags[tag]
		if !ok {
			if err := s.scalar(&id, `INSERT INTO commerce.product_tags(name, slug) VALUES ($1, $1) RETURNING id`, tag); err != nil {
				s.t.Fatal(err)
			}
			s.tags[tag] = id
		}
		s.exec(`INSERT INTO commerce.product_tag_links(product_id, tag_id) VALUES ($1, $2)`, product, id)
	}
	return variant
}

// call sends one request to a handler and decodes the {"data": …} envelope of a 2xx answer.
func call(h http.Handler, req *http.Request, out any) (int, []byte) {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	body := w.Body.Bytes()
	if out != nil && w.Code/100 == 2 {
		var envelope struct {
			Data json.RawMessage `json:"data"`
		}
		if json.Unmarshal(body, &envelope) != nil || json.Unmarshal(envelope.Data, out) != nil {
			return 0, body
		}
	}
	return w.Code, body
}

func jsonBody(v any) *bytes.Reader {
	if v == nil {
		return bytes.NewReader(nil)
	}
	raw, _ := json.Marshal(v)
	return bytes.NewReader(raw)
}

// adminCall drives /api/v1/… as the signed-in owner; a non-2xx answer is an error.
func (s *store) adminCall(method, path string, body, out any) error {
	req := httptest.NewRequest(method, "/api/v1/"+path, jsonBody(body))
	req.AddCookie(&http.Cookie{Name: "merqa_session", Value: s.session})
	req.Header.Set("Content-Type", "application/json")
	if code, raw := call(s.admin, req, out); code/100 != 2 {
		return fmt.Errorf("%s /api/v1/%s: %d %s", method, path, code, raw)
	}
	return nil
}

// shopper is one browser on the storefront: its own address and cookies.
type shopper struct {
	s       *store
	addr    string
	mu      sync.Mutex
	cookies map[string]string
}

func (s *store) shopper() *shopper {
	n := s.ip.Add(1)
	return &shopper{s: s, addr: fmt.Sprintf("198.51.%d.%d:40000", n/250, n%250+1), cookies: map[string]string{}}
}

// call drives /api/storefront/v1/… from the store's own origin and returns the status and body.
func (b *shopper) call(method, path string, body, out any) (int, []byte) {
	req := httptest.NewRequest(method, "http://"+b.s.host+"/api/storefront/v1/"+path, jsonBody(body))
	req.RemoteAddr = b.addr
	if method != http.MethodGet {
		req.Header.Set("Origin", "http://"+b.s.host)
		req.Header.Set("Content-Type", "application/json")
	}
	b.mu.Lock()
	for name, value := range b.cookies {
		req.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	b.mu.Unlock()
	w := httptest.NewRecorder()
	b.s.shop.ServeHTTP(w, req)
	b.mu.Lock()
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 || c.Value == "" {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	b.mu.Unlock()
	raw := w.Body.Bytes()
	if out != nil && w.Code == http.StatusOK {
		var envelope struct {
			Data json.RawMessage `json:"data"`
		}
		if json.Unmarshal(raw, &envelope) != nil || json.Unmarshal(envelope.Data, out) != nil {
			return 0, raw
		}
	}
	return w.Code, raw
}

// snapshot and restore model a lost answer: a browser that resends a request still holds the
// cookies it had before that request.
func (b *shopper) snapshot() map[string]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return maps.Clone(b.cookies)
}

func (b *shopper) restore(cookies map[string]string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cookies = maps.Clone(cookies)
}

func (b *shopper) must(method, path string, body, out any) error {
	if code, raw := b.call(method, path, body, out); code != http.StatusOK {
		return fmt.Errorf("%s %s: %d %s", method, path, code, raw)
	}
	return nil
}

// cartView is the part of the storefront cart the scenarios read.
type cartView struct {
	Total         int64 `json:"total"`
	DiscountTotal int64 `json:"discount_total"`
	TaxTotal      int64 `json:"tax_total"`
	Items         []struct {
		ID       int64 `json:"id"`
		Subtotal int64 `json:"subtotal"`
		Total    int64 `json:"total"`
	} `json:"items"`
	Discounts []struct {
		Code   string `json:"code"`
		Title  string `json:"title"`
		Amount int64  `json:"amount"`
	} `json:"discounts"`
}

var home = map[string]any{"first_name": "Ada", "last_name": "Lovelace", "address_1": "1 Main St", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}

func address(email string) map[string]any {
	a := map[string]any{"email": email}
	for k, v := range home {
		a[k] = v
	}
	return a
}

// address puts the shopper's addresses on the checkout and returns the cart it then quotes.
func (b *shopper) address(email string) (cartView, error) {
	var checkout struct {
		Cart cartView `json:"cart"`
	}
	err := b.must("PUT", "checkout/customer", map[string]any{"billing_address": address(email), "shipping_address": address(email)}, &checkout)
	return checkout.Cart, err
}

// placed is a submitted order.
type placed struct {
	ID     string
	Number string
	Total  int64
}

// refusalCode reads the error code of a storefront or admin error envelope.
func refusalCode(raw []byte) string {
	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &envelope)
	return envelope.Error.Code
}

// submit places the cash-on-delivery order at the expected total. A 4xx refusal comes back as
// its error code with a nil error.
func (b *shopper) submit(email string, expected int64) (placed, string, error) {
	var result struct {
		Order struct {
			Number string `json:"number"`
		} `json:"order"`
	}
	body := map[string]any{"billing_address": address(email), "shipping_address": address(email), "payment_method": "cod", "expected_total": expected}
	code, raw := b.call("POST", "checkout", body, &result)
	if code != http.StatusOK {
		if refusal := refusalCode(raw); code/100 == 4 && refusal != "" {
			return placed{}, refusal, nil
		}
		return placed{}, "", fmt.Errorf("POST checkout: %d %s", code, raw)
	}
	// The browser never sees the internal order ID (order-numbers.md): read it back by number.
	p := placed{Number: result.Order.Number}
	if err := b.s.db.QueryRow(context.Background(), `SELECT id::text, round(total_amount * 100)::bigint FROM commerce.orders WHERE number = $1`, p.Number).Scan(&p.ID, &p.Total); err != nil {
		return p, "", fmt.Errorf("order %s: %w", p.Number, err)
	}
	return p, "", nil
}

// rule creates an active versioned rule through the Admin API and returns its ID and revision.
func (s *store) rule(draft map[string]any) (int64, int32, error) {
	var out struct {
		ID       int64 `json:"id"`
		Revision int32 `json:"revision"`
	}
	base := map[string]any{"status": "active", "starts_at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), "combinable": true}
	for k, v := range draft {
		base[k] = v
	}
	err := s.adminCall("POST", "discount-rules", base, &out)
	return out.ID, out.Revision, err
}

func TestCreateDuplicateCodeReturnsConflictWithoutOrphan(t *testing.T) {
	s := startStore(t)
	draft := map[string]any{"method": "code", "title": "Welcome", "code": "WELCOME10", "definition": map[string]any{"version": 1, "action": map[string]any{"kind": "percent", "basis_points": 1000}}}
	if _, _, err := s.rule(draft); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.rule(draft); err == nil || !strings.Contains(err.Error(), "409") || !strings.Contains(err.Error(), "code_taken") {
		t.Fatalf("second create: %v", err)
	}
	var count int
	if err := s.scalar(&count, "SELECT count(*) FROM commerce.discounts WHERE title='Welcome'"); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestAdminUploadReachesStorefrontMediaRoute(t *testing.T) {
	s := startStore(t)
	s.exec("UPDATE stores SET password_enabled=false WHERE singleton")
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	part, err := writer.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="file"; filename="shop.jpg"`}, "Content-Type": {"image/jpeg"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(part, image.NewGray(image.Rect(0, 0, 8, 7)), nil); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	post := httptest.NewRequest("POST", "/api/v1/files", &form)
	post.AddCookie(&http.Cookie{Name: "merqa_session", Value: s.session})
	post.Header.Set("Content-Type", writer.FormDataContentType())
	post.Header.Set("X-Merqa-Idempotency-Key", uuid.NewString())
	var out struct{ URL string }
	if code, body := call(s.admin, post, &out); code != 201 {
		t.Fatalf("upload: %d %s", code, body)
	}
	get := httptest.NewRequest("GET", "https://"+s.host+out.URL, nil)
	w := httptest.NewRecorder()
	s.shop.ServeHTTP(w, get)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" || w.Header().Get("ETag") == "" || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("read: %d %v %.128s", w.Code, w.Header(), w.Body.String())
	}
	if _, err := jpeg.Decode(w.Body); err != nil {
		t.Fatal(err)
	}
}
