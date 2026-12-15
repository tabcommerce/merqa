package publicapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes/publicapi"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/discounts"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/api/internal/modules/recovery"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/platform/pgtest"
)

// TestRestrictedOrdersAndRecoveriesOperationsNeedTheirGrant verifies that orders.read,
// recoveries.read, and recoveries.write are restricted installation-only scopes, that owner
// integration tokens and installations lacking the scope are refused, and that granted
// installations read minimized order projections, read abandoned checkouts, and issue
// verified storefront recovery links.
func TestRestrictedOrdersAndRecoveriesOperationsNeedTheirGrant(t *testing.T) {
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
	ordersSvc := orders.New(orders.Deps{DB: db, Audit: log})
	_, cap := seedOrderShop(t, db, h.store)
	order, _ := placeOrder(t, ordersSvc, audit.Actor{StoreID: h.store, UserID: h.user}, orders.ManualOrder{LineItems: []orders.ManualLine{{ProductID: cap, Quantity: 2}}})
	orderPath := fmt.Sprintf("/orders/%d", order)
	recoverySvc := recovery.New(recovery.Deps{
		StorefrontURL: func(context.Context, uuid.UUID) (string, error) {
			return "https://shop.example.test", nil
		},
	})
	recoverySvc.BindCommerce(db)
	source := h.store
	exec := func(query string, args ...any) {
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO commerce.checkout_cart_commits(source_id,session_hash,revision,generation,selection,quote_digest,quote,quote_expires,changed_at,abandon_at,marketing,consent_version,preference_at,consent_expires)
        VALUES($1,sha256('basket'),1,2,'{"billing":{"email":"buyer@example.test"},"lines":[{"id":10,"quantity":1}]}',sha256('quote'),'{"currency":"USD","decimals":2,"total":4500}',now()+interval '1 hour',now()-interval '65 minutes',now()-interval '5 minutes',true,1,now()-interval '60 minutes',now()+interval '24 hours')`, source)
	exec(`UPDATE commerce.checkout_cart_commits SET announced_change=change_id,announced_consent=consent_version,announced_at=abandon_at WHERE true`)
	var id, version string
	if err := db.QueryRow(ctx, `SELECT resource_id::text,version::text FROM commerce.checkout_recovery_entries WHERE true`).Scan(&id, &version); err != nil {
		t.Fatal(err)
	}
	path := "/recoveries/" + id
	body := `{"expected_version":"` + version + `"}`
	shop := func(context.Context, uuid.UUID) (stores.PublicShop, error) { return stores.PublicShop{}, nil }
	h.router = chi.NewRouter()
	publicapi.NewHandler(h.tokens, products.New(products.Deps{DB: db, Audit: log}), nil, discounts.New(discounts.Deps{Audit: log}), shop).
		WithOrders(ordersSvc).
		WithRecoveries(recoverySvc).
		Register(openapi.NewPublicAPI(h.router, "development", logger))

	// Owner credentials cannot hold or call restricted orders/recoveries scopes.
	made, err := h.tokens.Create(ctx, h.user, h.store, integrations.CreateRequest{ID: uuid.New(), Name: "Every owner scope", Scopes: integrations.Scopes, ExpiresAt: time.Now().Add(48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	ownerToken := made.Token
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/orders", ""},
		{"GET", orderPath, ""},
		{"GET", "/recoveries", ""},
		{"GET", path, ""},
		{"POST", path + "/link", body},
	} {
		if w := h.call(tc.method, tc.path, tc.body, ownerToken); w.Code != 403 || errorCode(w) != "forbidden" {
			t.Errorf("owner credential %s %s: got %d %s, want 403 forbidden", tc.method, tc.path, w.Code, w.Body.String())
		}
	}

	// An installation with orders.read can read orders (minimized projection) but not recoveries.
	shippoTok := h.token("orders.read")
	if w := h.call("GET", "/orders", "", shippoTok); w.Code != 200 || !strings.Contains(w.Body.String(), fmt.Sprintf(`"number":"%d"`, order)) {
		t.Fatalf("GET /orders with orders.read: %d %s", w.Code, w.Body.String())
	}
	w := h.call("GET", orderPath, "", shippoTok)
	if w.Code != 200 {
		t.Fatalf("GET %s with orders.read: %d %s", orderPath, w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"pending_quantity":2`) || !strings.Contains(w.Body.String(), `"postcode":"75001"`) || strings.Contains(w.Body.String(), `"notes"`) {
		t.Errorf("GET %s projection unexpected: %s", orderPath, w.Body.String())
	}
	if w := h.call("GET", "/recoveries", "", shippoTok); w.Code != 403 {
		t.Errorf("orders.read token reached /recoveries: %d", w.Code)
	}

	// An installation with recoveries.read can read recoveries but cannot issue links without recoveries.write.
	readOnlyRecTok := h.token("recoveries.read")
	if w := h.call("GET", "/recoveries", "", readOnlyRecTok); w.Code != 200 || !strings.Contains(w.Body.String(), `"buyer@example.test"`) {
		t.Fatalf("GET /recoveries with recoveries.read: %d %s", w.Code, w.Body.String())
	}
	if w := h.call("GET", path, "", readOnlyRecTok); w.Code != 200 || !strings.Contains(w.Body.String(), `"consent":"subscribed"`) {
		t.Fatalf("GET /recoveries/15 with recoveries.read: %d %s", w.Code, w.Body.String())
	}
	if w := h.call("POST", path+"/link", body, readOnlyRecTok); w.Code != 403 {
		t.Errorf("recoveries.read token issued link: %d", w.Code)
	}

	// An installation with recoveries.read + recoveries.write can issue a verified storefront recovery link.
	klaviyoTok := h.token("recoveries.read", "recoveries.write")
	w = h.call("POST", path+"/link", body, klaviyoTok)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "https://shop.example.test/checkouts/recover/"+id+"#token=") {
		t.Fatalf("POST /recoveries/15/link with recoveries.write: %d %s", w.Code, w.Body.String())
	}
}

// TestPublicOrderCarriesMarketingTotals: what a marketing app needs to report revenue (totals, coupons,
// billing location, line prices and images, paid/completed dates) is in the minimized order projection.
func TestPublicOrderCarriesMarketingTotals(t *testing.T) {
	s := shipmentHarness(t)
	s.stock(3, 5)
	ctx := t.Context()
	shipping := []orders.ManualShippingLine{{MethodTitle: "Colissimo", Amount: "6.50"}}
	id, lines := placeOrder(t, s.orders, s.actor, orders.ManualOrder{LineItems: []orders.ManualLine{{ProductID: s.tee, Quantity: 3}}, ShippingLines: &shipping})
	// The order as checkout leaves one bought with a code: 5.00 off its line, and the line's picture.
	s.exec(`UPDATE commerce.order_lines SET total_net=55, image_url='https://shop.example.test/tee.jpg' WHERE id=$1`, lines[0])
	s.exec(`UPDATE commerce.orders SET discount_total=5, total_amount=61.5 WHERE id=$1`, id)
	s.exec(`INSERT INTO commerce.order_discounts(order_id,code,title,discount_amount,discount_tax) VALUES($1,'WELCOME','Welcome',5,0)`, id)
	if _, err := s.orders.AddNote(ctx, s.actor, id, "secret note", false, ""); err != nil {
		t.Fatal(err)
	}
	ops, err := s.orders.Operations(ctx, s.store, id)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := s.orders.Operate(ctx, s.actor, id, "mark-paid", "", orders.OperationInput{Key: uuid.NewString(), ExpectedVersion: ops.Version}); err != nil || out.Status != "saved" {
		t.Fatalf("mark paid: %+v %v", out, err)
	}
	if _, err := s.orders.SetStatus(ctx, s.actor, id, "completed"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.orders.Refund(ctx, s.actor, id, orders.RefundInput{Amount: "10.00", IdempotencyKey: "refund-key-000000001"}); err != nil {
		t.Fatal(err)
	}
	tok := s.token("orders.read")
	w := s.call("GET", fmt.Sprintf("/orders/%d", id), "", tok)
	if w.Code != 200 {
		t.Fatalf("GET order: %d %s", w.Code, w.Body.String())
	}
	var got struct {
		Data struct {
			Status        string   `json:"status"`
			CouponCodes   []string `json:"coupon_codes"`
			DatePaid      string   `json:"date_paid"`
			DateCompleted string   `json:"date_completed"`
			LineItems     []struct {
				Subtotal string `json:"subtotal"`
				Total    string `json:"total"`
				ImageURL string `json:"image_url"`
			} `json:"line_items"`
		} `json:"data"`
	}
	body := w.Body.String()
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	d := got.Data
	if d.Status != "completed" || !strings.Contains(body, `"total":"61.50"`) || !strings.Contains(body, `"subtotal":"60.00"`) || !strings.Contains(body, `"discount_total":"5.00"`) ||
		!strings.Contains(body, `"shipping_total":"6.50"`) || !strings.Contains(body, `"total_refunded":"10.00"`) {
		t.Errorf("order totals missing: %s", body)
	}
	if len(d.CouponCodes) != 1 || d.CouponCodes[0] != "WELCOME" || !strings.Contains(body, `"city":"Paris"`) || !strings.Contains(body, `"country":"FR"`) {
		t.Errorf("coupons/billing missing: %s", body)
	}
	if len(d.DatePaid) != 19 || len(d.DateCompleted) != 19 {
		t.Errorf("dates: %q %q", d.DatePaid, d.DateCompleted)
	}
	if len(d.LineItems) != 1 || d.LineItems[0].ImageURL != "https://shop.example.test/tee.jpg" || d.LineItems[0].Subtotal != "60.00" || d.LineItems[0].Total != "55.00" {
		t.Errorf("line prices/images missing: %s", body)
	}
	if strings.Contains(body, "secret note") || strings.Contains(body, "payment_method") || strings.Contains(body, `"refunds"`) {
		t.Errorf("order projection leaks notes or payment details: %s", body)
	}
}
