package publicapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes/publicapi"
	"tabcommerce.io/api/internal/modules/analytics"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/customers"
	"tabcommerce.io/api/internal/modules/discounts"
	"tabcommerce.io/api/internal/modules/forms"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/api/internal/modules/recovery"
	"tabcommerce.io/api/internal/modules/reviews"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/modules/subscriptions"
	"tabcommerce.io/domain/support"
	"tabcommerce.io/domain/supportwake"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

type publicHarness struct {
	t           *testing.T
	db          *pgxpool.Pool
	store, user uuid.UUID
	tokens      *integrations.Service
	support     *support.Service
	wake        *supportwake.Service
	router      chi.Router
	shop        stores.PublicShop
}

func newPublicHarness(t *testing.T, markets publicapi.MarketsReader) *publicHarness {
	t.Helper()
	db := pgtest.Pool(t)
	ctx := context.Background()
	h := &publicHarness{t: t, db: db, store: pgtest.Store(t, db), user: uuid.New()}
	if _, e := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'API owner','test')`, h.user, h.user.String()+"@example.test"); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Exec(ctx, `DELETE FROM users WHERE id=$1`, h.user) })
	if _, e := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, h.user); e != nil {
		t.Fatal(e)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h.tokens = integrations.New(integrations.Deps{DB: db, Now: time.Now, Logger: logger})
	log := audit.New(audit.Deps{DB: db, Logger: logger})
	shop := func(context.Context, uuid.UUID) (stores.PublicShop, error) { return h.shop, nil }
	h.router = chi.NewRouter()
	handler := publicapi.NewHandler(h.tokens, products.New(products.Deps{DB: db, Audit: log}), content.New(content.Deps{DB: db, Audit: log}), discounts.New(discounts.Deps{DB: db, Audit: log}), shop).WithMarkets(markets).
		WithOrders(orders.New(orders.Deps{DB: db, Audit: log})).
		WithCustomers(customers.New(customers.Deps{DB: db, Audit: log, IDs: testCustomerIDs}))
	recoveries := recovery.New(recovery.Deps{StorefrontURL: func(context.Context, uuid.UUID) (string, error) { return "https://shop.test", nil }})
	recoveries.BindCommerce(db)
	adminKey, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sfKey, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	h.support = support.New(db, filepath.Join(t.TempDir(), "assets"))
	h.wake = supportwake.New(db, adminKey)
	handler.WithSupport(h.support).WithSupportWake(h.wake)
	handler.WithAnalytics(analytics.New(analytics.Deps{DB: db})).WithRecoveries(recoveries).WithReviews(reviews.New(reviews.Deps{DB: db, Audit: log, Now: time.Now, Key: adminKey, StorefrontKey: sfKey.Public()})).WithSubscriptions(subscriptions.New(db))
	api := openapi.NewPublicAPI(h.router, "development", logger)
	handler.Register(api)
	handler.RegisterForms(api, forms.New(db))
	h.router.Handle("/mcp", handler.MCP("https://admin.example.test"))
	return h
}

func (h *publicHarness) token(scopes ...string) string {
	token, _ := h.credential(scopes...)
	return token
}

func (h *publicHarness) credential(scopes ...string) (string, uuid.UUID) {
	h.t.Helper()
	made, e := h.tokens.Create(context.Background(), h.user, h.store, integrations.CreateRequest{ID: uuid.New(), Name: "Test " + uuid.NewString(), Scopes: scopes, ExpiresAt: time.Now().Add(48 * time.Hour)})
	if e != nil {
		h.t.Fatal(e)
	}
	return made.Token, made.Credential.ID
}

func (h *publicHarness) call(method, path, body, bearer string) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(method, "/api/public/v1"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, req)
	return w
}

func errorCode(w *httptest.ResponseRecorder) string {
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return body.Error.Code
}

func TestPublicDiscountScopeAndStoreIsolation(t *testing.T) {
	h := newPublicHarness(t, nil)
	catalog, reader, writer := h.token("products.read", "products.write", "collections.write"), h.token("discounts.read"), h.token("discounts.write")
	operations := []struct{ method, path, body, scope string }{
		{"GET", "/discounts", "", "discounts.read"},
		{"GET", "/discounts/41", "", "discounts.read"},
		{"POST", "/discounts", `{"idempotency_key":"key-0123456789abcdef","discount":{"code":"SPRING10","discount_type":"percent","amount":"10"}}`, "discounts.write"},
		{"PATCH", "/discounts/41", `{"expected_version":"VERSION-1","discount":{"amount":"12"}}`, "discounts.write"},
		{"POST", "/discounts/41/end", `{"expected_version":"VERSION-1"}`, "discounts.write"},
		{"DELETE", "/discounts/41?expected_version=VERSION-1", "", "discounts.write"},
	}
	for _, op := range operations {
		if w := h.call(op.method, op.path, op.body, ""); w.Code != 401 {
			t.Errorf("%s %s without a credential = %d", op.method, op.path, w.Code)
		}
		// A credential issued before the discount scopes existed, however broad, reaches nothing here.
		if w := h.call(op.method, op.path, op.body, catalog); w.Code != 403 {
			t.Errorf("%s %s with catalog scopes = %d %s", op.method, op.path, w.Code, w.Body.String())
		}
		other := reader
		if op.scope == "discounts.read" {
			other = writer
		}
		// Read does not imply write and write does not imply read.
		if w := h.call(op.method, op.path, op.body, other); w.Code != 403 {
			t.Errorf("%s %s with the other discount scope = %d %s", op.method, op.path, w.Code, w.Body.String())
		}
	}
	for _, op := range operations[2:] {
		w := h.call(op.method, op.path, op.body, writer)
		if w.Code != 503 || errorCode(w) != "discount_writes_unavailable" {
			t.Errorf("%s %s: %d %s", op.method, op.path, w.Code, w.Body)
		}
	}
	if w := h.call("GET", "/discounts", "", reader); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	req := httptest.NewRequest("GET", "/api/public/v1/discounts?store_id="+uuid.NewString(), nil)
	req.Header.Set("Authorization", "Bearer "+reader)
	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, req)
	if w.Code != 422 {
		t.Errorf("a store named by the caller = %d", w.Code)
	}
}

func TestPublicDiscountRejectsPrivateFieldsAndUnconditionalWrites(t *testing.T) {
	h := newPublicHarness(t, nil)
	token := h.token("discounts.write")
	for _, op := range [][3]string{{"PATCH", "/discounts/41", `{"discount":{"amount":"12"}}`}, {"POST", "/discounts/41/end", `{}`}, {"DELETE", "/discounts/41", ""}, {"POST", "/discounts", `{"discount":{"code":"X"}}`}, {"POST", "/discounts", `{"idempotency_key":"key-0123456789abcdef","discount":{"code":"X","email_restrictions":["a@b.example"]}}`}, {"PATCH", "/discounts/41", `{"expected_version":"old","discount":{"email_restrictions":[]}}`}} {
		if w := h.call(op[0], op[1], op[2], token); w.Code != 422 {
			t.Fatalf("%s %s: %d %s", op[0], op[1], w.Code, w.Body)
		}
	}
}

func TestPublicDiscountWritesRequireScope(t *testing.T) {
	h := newPublicHarness(t, nil)
	body := `{"title":"Test","status":"draft","method":"automatic","starts_at":"2026-01-01T00:00:00Z","combinable":true,"definition":{"version":1,"action":{"kind":"percent","basis_points":500}}}`
	if w := h.call("POST", "/discount-rules", body, h.token("discounts.read")); w.Code != 403 {
		t.Fatalf("reader created a rule: %d %s", w.Code, w.Body)
	}
	if w := h.call("POST", "/discount-rules", body, h.token("discounts.write")); w.Code != 201 {
		t.Fatalf("writer: %d %s", w.Code, w.Body)
	}
}

func TestOrderDiscountAllocationPages(t *testing.T) {
	h := restrictedHarness(t)
	ctx := t.Context()
	var id int64
	if err := h.db.QueryRow(ctx, `INSERT INTO commerce.orders DEFAULT VALUES RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(ctx, `WITH rules AS (
 INSERT INTO commerce.discounts(title,method,status,starts_at,definition)
 SELECT 'Campaign','automatic','active',now(),'{"version":1}'::jsonb FROM generate_series(1,500) RETURNING id
), lines AS (
 INSERT INTO commerce.order_lines(order_id,quantity) SELECT $1,1 FROM generate_series(1,500) RETURNING id
)
INSERT INTO commerce.order_discount_allocations(discount_id,order_line_id,amount_minor)
SELECT r.id,l.id,17 FROM (SELECT id,row_number() OVER(ORDER BY id) AS n FROM rules) r
JOIN (SELECT id,row_number() OVER(ORDER BY id) AS n FROM lines) l ON l.n=r.n OR l.n=1+(r.n % 500)
`, id); err != nil {
		t.Fatal(err)
	}
	token := h.token("orders.read")
	var rule, line, total int64
	count := 0
	for range 11 {
		path := fmt.Sprintf("/orders/%d/discount-allocations?limit=100&after_rule_id=%d&after_line_id=%d", id, rule, line)
		w := h.call("GET", path, "", token)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		var page struct {
			Data []struct {
				Rule   int64 `json:"rule_id"`
				Line   int64 `json:"line_id"`
				Amount int64 `json:"amount_minor"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		for _, r := range page.Data {
			if r.Rule < rule || r.Rule == rule && r.Line <= line {
				t.Fatal("cursor order")
			}
			rule, line = r.Rule, r.Line
			total += r.Amount
			count++
		}
	}
	if count != 1000 || total != 17000 {
		t.Fatalf("%d rows, total %d", count, total)
	}
}

func TestDiscountBatchListPagesByRule(t *testing.T) {
	h := newPublicHarness(t, nil)
	ctx := t.Context()
	var rule int64
	if err := h.db.QueryRow(ctx, `INSERT INTO commerce.discounts(title,method,status,starts_at,definition) VALUES('Codes','code','active',now(),'{"version":1,"action":{"kind":"free_shipping"}}') RETURNING id`).Scan(&rule); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"A", "B", "C"} {
		if _, err := h.db.Exec(ctx, `INSERT INTO commerce.discount_code_batches(discount_id,total,generated,length,prefix,status) VALUES($1,10,5,8,$2,'running')`, rule, prefix); err != nil {
			t.Fatal(err)
		}
	}
	tok := h.token("discounts.read")
	path := fmt.Sprintf("/discount-rules/%d/code-batches?limit=2", rule)
	if w := h.call("GET", path, "", h.token("discounts.write")); w.Code != 403 {
		t.Fatalf("write-only: %d", w.Code)
	}
	var last int64
	for i, want := range []int{2, 1, 0} {
		w := h.call("GET", fmt.Sprintf("%s&after_id=%d", path, last), "", tok)
		var resp struct {
			Data []discounts.CodeBatch `json:"data"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil || len(resp.Data) != want {
			t.Fatalf("page %d: %d %s", i, w.Code, w.Body)
		}
		for _, b := range resp.Data {
			if b.ID <= last || b.DiscountID != rule || b.Total != 10 || b.Generated != 5 || b.Status != "running" {
				t.Fatal(b)
			}
			last = b.ID
		}
	}
}

func TestDiscountDefinitionPointersAndExpandedSimulation(t *testing.T) {
	h := newPublicHarness(t, nil)
	writer, reader := h.token("discounts.write"), h.token("discounts.read")
	draft := `{"title":"Test","status":"draft","method":"automatic","starts_at":"2026-01-01T00:00:00Z","combinable":true,"definition":{"version":2,"action":{"kind":"bundle","amount_minor":4,"components":[{"variant":1,"quantity":0}]}}}`
	for _, tc := range []struct{ method, path, body, field string }{
		{"POST", "/discount-rules", strings.Replace(draft, `"quantity":0`, `"quantity":1,"unknown.x[0]/~":false`, 1), "/definition/action/components/0/unknown.x[0]~1~0"},
		{"POST", "/discount-rules", strings.Replace(draft, `"quantity":0`, `"quantity":1},{"variant":2,"quantity":99999999999999999999999`, 1), "/definition/action/components/1/quantity"},
		{"POST", "/discount-rules", strings.Replace(draft, `"quantity":0`, `"quantity":99999999999999999999999`, 1), "/definition/action/components/0/quantity"},
		{"POST", "/discount-rules", strings.Replace(draft, `"amount_minor":4`, `"amount_minor":99999999999999999999999`, 1), "/definition/action/amount_minor"},
		{"POST", "/discount-rules", strings.Replace(draft, `"amount_minor":4`, `"amount_minor":4.3`, 1), "/definition/action/amount_minor"},
		{"POST", "/discount-rules", strings.Replace(draft, `"amount_minor":4,`, "", 1), "/definition/action/amount_minor"},
		{"POST", "/discount-rules", strings.Replace(draft, `"kind":"bundle","amount_minor":4,"components":[{"variant":1,"quantity":0}]`, `"kind":"tiered","steps":[{"minimum":1}]`, 1), "/definition/action/steps/0/amount"},
		{"POST", "/discount-rules", draft, "/definition/action/components/0/quantity"},
		{"PUT", "/discount-rules/1", `{"revision":1,"rule":` + draft + `}`, "/rule/definition/action/components/0/quantity"},
	} {
		w := h.call(tc.method, tc.path, tc.body, writer)
		if w.Code != 422 || !strings.Contains(w.Body.String(), `"field":"`+tc.field+`"`) {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
	}
	body := `{"cart":{"currency":"USD","lines":[{"variant":1,"quantity":3,"base_minor":300}],"action_facts":{"gifts":[{"variant":9,"available":1,"unit_minor":70}]}},"rules":[{"id":7,"revision":1,"method":"automatic","combinable":true,"definition":{"version":2,"action":{"kind":"gift_loop","gift_variant":9,"buy":2,"get":2}}}]}`
	invalid := strings.Replace(body, `"kind":"gift_loop","gift_variant":9,"buy":2,"get":2`, `"kind":"bundle","components":[{"variant":1,"quantity":1}]`, 1)
	if w := h.call("POST", "/discount-rules/simulate", invalid, reader); w.Code != 422 || !strings.Contains(w.Body.String(), `"field":"/rules/0/definition/action/amount_minor"`) {
		t.Fatalf("invalid simulation: %d %s", w.Code, w.Body)
	}
	w := h.call("POST", "/discount-rules/simulate", body, reader)
	var response struct {
		Data discounts.SimulationQuote `json:"data"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Data.GiftLines[7] != 1 || response.Data.Shortfalls[7] != 1 || response.Data.Cart.Lines[1].Variant != 9 || response.Data.Occupied[7][0] != 2 || response.Data.TotalMinor != 70 || response.Data.Outcomes[0].Reason != "applied_with_shortfall" {
		t.Fatalf("quote %d: %s", w.Code, w.Body)
	}
}

func TestDiscountSimulationScopesRulesByCurrency(t *testing.T) {
	h := newPublicHarness(t, nil)
	token := h.token("discounts.read")
	const path = "/discount-rules/simulate"
	const body = `{
	  "cart":{"currency":"USD","lines":[{"quantity":1,"base_minor":500}]},
	  "rules":[
	    {"id":10,"revision":1,"currency":"EUR","exclusive_group":"offers","method":"automatic","combinable":true,"definition":{"version":1,"action":{"kind":"fixed","amount_minor":100}}},
	    {"id":11,"revision":1,"currency":"USD","exclusive_group":"offers","method":"automatic","combinable":true,"definition":{"version":1,"action":{"kind":"fixed","amount_minor":50}}},
	    {"id":12,"revision":1,"method":"automatic","combinable":true,"definition":{"version":1,"action":{"kind":"fixed","amount_minor":5}}}
	  ]}`
	w := h.call("POST", path, body, token)
	var response struct {
		Data discounts.SimulationQuote `json:"data"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil {
		t.Fatalf("quote %d: %s", w.Code, w.Body)
	}
	q := response.Data
	if q.TotalMinor != 55 || len(q.Allocations) != 2 || q.Allocations[0].RuleID != 11 || q.Allocations[1].RuleID != 12 {
		t.Fatalf("total %d, allocations %+v", q.TotalMinor, q.Allocations)
	}
	want := []discounts.SimulationOutcome{
		{RuleID: 10, Reason: "no_qualifying_benefit"},
		{RuleID: 11, Applied: true, Reason: "applied", AffectedQuantity: 1},
		{RuleID: 12, Applied: true, Reason: "applied", AffectedQuantity: 1},
	}
	if !slices.Equal(q.Outcomes, want) {
		t.Fatalf("outcomes %+v, want %+v", q.Outcomes, want)
	}
	if w := h.call("POST", path, strings.Replace(body, `"EUR"`, `"eur"`, 1), token); w.Code != 422 {
		t.Fatalf("invalid currency %d: %s", w.Code, w.Body)
	}
}
