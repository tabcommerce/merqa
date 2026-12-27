package paymentledger_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/bootstrap"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/svc"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/pgtest"
)

type receiptFixture struct {
	db     *pgxpool.Pool
	router http.Handler
	access accounts.Access
}

func setupReceipt(t *testing.T) receiptFixture {
	t.Helper()
	db := pgtest.Pool(t)
	return receiptRouter(t, db)
}

func receiptRouter(t *testing.T, db *pgxpool.Pool) receiptFixture {
	t.Helper()
	r := chi.NewRouter()
	sc := &svc.ServiceContext{DB: db, Logger: slog.New(slog.DiscardHandler), Now: time.Now, Config: svc.Config{PreviewOrigin: "https://{token}.preview.test"}}
	bootstrap.NewRegistry(sc, bootstrap.NewModules(sc)).Register(openapi.NewAPI(r, "development", sc.Logger))
	return receiptFixture{db, r, accounts.Access{StoreID: pgtest.Store(t, db), UserID: uuid.New(), Role: "staff", Permissions: []string{"orders.read"}}}
}

func (f receiptFixture) capture(t *testing.T, store, id uuid.UUID) {
	t.Helper()
	if _, err := f.db.Exec(t.Context(), `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor) VALUES($1,'retired-origin',$2,1,1,'stripe','test',$3,1,$4,'USD',1088)`, id, id.String(), store.String(), "pi_"+id.String()); err != nil {
		t.Fatal(err)
	}
}

func (f receiptFixture) get(t *testing.T, path string, access accounts.Access, want int) []byte {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/payment-receipts"+path, nil)
	req = req.WithContext(identity.WithAccess(req.Context(), access))
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("GET %s: got %d, want %d: %s", path, w.Code, want, w.Body.String())
	}
	if want == 200 && !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("missing private cache policy")
	}
	return w.Body.Bytes()
}

// N-9: the comparison reads the store's own order the capture paid for, only for the store and the
// permission that may read the receipt. A native order that agrees with its payment matches.
func TestCaptureComparisonReadsTheNativeOrder(t *testing.T) {
	f := setupReceipt(t)
	id := uuid.New()
	store := f.access.StoreID
	f.capture(t, store, id)
	path := "/" + id.String() + "/comparison"
	foreign := f.access
	foreign.StoreID = uuid.New()
	f.get(t, path, foreign, 404)
	denied := f.access
	denied.Permissions = []string{"customers.read"}
	f.get(t, path, denied, 403)
	f.get(t, "/"+uuid.NewString()+"/comparison", f.access, 404)
	type comparison struct {
		Result   string   `json:"result"`
		Received *int64   `json:"native_received_minor"`
		Refunded *int64   `json:"native_refunded_minor"`
		Holds    []string `json:"native_holds"`
	}
	compare := func(path string) comparison {
		t.Helper()
		var v struct{ Data comparison }
		if b := f.get(t, path, f.access, 200); json.Unmarshal(b, &v) != nil {
			t.Fatalf("comparison %s", b)
		}
		return v.Data
	}
	if got := compare(path); got.Result != "in_progress" {
		t.Fatalf("capture without its order: %+v", got)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.db.Exec(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	paid := uuid.New()
	exec(`INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,woo_order_id,order_version,currency_scale) VALUES($1,'native',$2,1,1,'stripe','test',$3,1,$4,'EUR',6902,9001,1,2)`, paid, paid.String(), store.String(), "pi_"+paid.String())
	path = "/" + paid.String() + "/comparison"
	if got := compare(path); got.Result != "not_found" {
		t.Fatalf("missing order: %+v", got)
	}
	exec(`INSERT INTO commerce.orders(id,checkout_id,provider_reference,currency,price_decimals,total_amount,refunded_total,funds_state) VALUES(9001,$1,$2,'EUR',2,69.02,0,'paid')`, paid, "pi_"+paid.String())
	for _, step := range []struct {
		sql, want string
		received  int64
	}{
		{``, "matches", 6902},
		{`UPDATE commerce.orders SET fulfillment_holds='{stock_shortfall}' WHERE id=9001`, "stock_shortfall", 6902},
		{`UPDATE commerce.orders SET fulfillment_holds='{address}' WHERE id=9001`, "hold", 6902},
		{`UPDATE commerce.orders SET fulfillment_holds=NULL, refunded_total=4.90 WHERE id=9001`, "refund_mismatch", 6902},
		{`UPDATE commerce.orders SET refunded_total=0, total_amount=70 WHERE id=9001`, "capture_mismatch", 7000},
		{`UPDATE commerce.orders SET total_amount=69.025 WHERE id=9001`, "native_mismatch", 0},
		{`UPDATE commerce.orders SET total_amount=69.02, currency='USD' WHERE id=9001`, "native_mismatch", 0},
		{`UPDATE commerce.orders SET currency='EUR', provider_reference='pi_other' WHERE id=9001`, "identity_mismatch", 0},
		{`UPDATE commerce.orders SET provider_reference=$1 WHERE id=9001`, "matches", 6902},
	} {
		if step.sql != "" {
			if strings.Contains(step.sql, "$1") {
				exec(step.sql, "pi_"+paid.String())
			} else {
				exec(step.sql)
			}
		}
		got := compare(path)
		if got.Result != step.want || (step.received != 0) != (got.Received != nil) || got.Received != nil && *got.Received != step.received {
			t.Fatalf("after %q: %+v, want %s", step.sql, got, step.want)
		}
	}
	// It stays readable while the store winds down.
	exec(`INSERT INTO store_exit(requested_at) VALUES(to_timestamp(0.000002))`)
	if got := compare(path); got.Result != "matches" || *got.Refunded != 0 {
		t.Fatalf("winding down: %+v", got)
	}
}

func TestReceiptReadAfterDowngrade(t *testing.T) {
	f := setupReceipt(t)
	id, command := uuid.New(), uuid.New()
	store := f.access.StoreID
	f.capture(t, store, id)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.db.Exec(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO store_exit(requested_at) VALUES(to_timestamp(0.000002))`)
	path := "/" + id.String()
	f.get(t, path, accounts.Access{}, 401)
	f.get(t, path, accounts.Access{StoreID: store, UserID: f.access.UserID, Role: "staff", Permissions: []string{"customers.read"}}, 403)
	foreign := f.access
	foreign.StoreID = uuid.New()
	f.get(t, path+"?store_id="+store.String(), foreign, 404)

	type refund struct {
		Review    string `json:"review_state"`
		ID        string `json:"id"`
		Kind      string `json:"kind"`
		State     string `json:"state"`
		Amount    int64  `json:"amount_minor"`
		WooID     int64  `json:"woo_refund_id"`
		Reference string `json:"refund_reference"`
	}
	read := func(funds, projection, fulfillment string, confirmed, pending, unprojected int64) []refund {
		t.Helper()
		body := f.get(t, path, f.access, 200)
		for _, internal := range []string{command.String(), "command_id", "intent_digest", "dispatch_started", "expected_version", "woo_signer"} {
			if strings.Contains(string(body), internal) {
				t.Fatalf("response exposes internal %s", internal)
			}
		}
		var result struct {
			Data struct {
				ID          uuid.UUID         `json:"id"`
				Captured    int64             `json:"captured_minor"`
				Confirmed   int64             `json:"refunded_minor"`
				Pending     int64             `json:"pending_refund_minor"`
				Unprojected int64             `json:"unprojected_refund_minor"`
				Balance     int64             `json:"balance_minor"`
				Refundable  int64             `json:"refundable_minor"`
				Funds       string            `json:"funds"`
				Stock       string            `json:"stock"`
				Projection  string            `json:"woo_projection"`
				Eligibility string            `json:"fulfillment_eligibility"`
				Disputes    map[string]string `json:"disputes"`
				OrderID     int64             `json:"woo_order_id"`
				Refunds     struct {
					Nodes []refund `json:"nodes"`
				} `json:"refunds"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &result); err != nil {
			t.Fatal(err)
		}
		d := result.Data
		wantRefundable := int64(0)
		if pending == 0 && unprojected == 0 && projection == "original_lines_recorded" {
			wantRefundable = 1088 - confirmed
		}
		if d.Refundable != wantRefundable {
			t.Fatalf("refundable: got %d, want %d", d.Refundable, wantRefundable)
		}
		if d.ID != id || d.Captured != 1088 || d.Confirmed != confirmed || d.Pending != pending || d.Unprojected != unprojected || d.Balance != 1088-confirmed || d.Funds != funds || d.Stock != "unknown" || d.Projection != projection || d.Eligibility != fulfillment || d.Refunds.Nodes == nil {
			t.Fatalf("unexpected receipt %s", body)
		}
		if projection == "original_lines_recorded" && (d.OrderID != 51 || d.Disputes["dp_old"] != "lost") {
			t.Fatalf("lost original order or dispute: %s", body)
		}
		return d.Refunds.Nodes
	}
	if len(read("captured", "unverified", "unknown", 0, 0, 0)) != 0 {
		t.Fatal("unexpected refund")
	}
	exec(`UPDATE commerce.payment_captures SET woo_order_id=51,disputes='{"dp_old":"cleared"}',dispute_revision=1 WHERE id=$1`, id)
	read("captured", "order_id_recorded", "unknown", 0, 0, 0)
	exec(`UPDATE commerce.payment_captures SET original_lines='{"42":{"quantity":2,"net":1088,"taxes":{}}}',disputes='{"dp_old":"lost"}',dispute_revision=2 WHERE id=$1`, id)
	read("captured", "original_lines_recorded", "shipping_blocked", 0, 0, 0)
	exec(`INSERT INTO commerce.payment_refunds(command_id,receipt_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state) VALUES($1,$2,$3,sha256('intent'),544,0,'{"42":{"quantity":1,"net":544,"taxes":{}}}','online','pending')`, command, id, f.access.UserID)
	exec(`INSERT INTO commerce.payment_outbox(event_id,business_key,topic,body,state) VALUES(gen_random_uuid(),$1,'payment.recheck','fact','quarantined')`, "refund:"+command.String())
	rows := read("captured", "original_lines_recorded", "shipping_blocked", 0, 544, 0)
	if len(rows) != 1 || len(rows[0].ID) != 64 || rows[0].State != "pending" || rows[0].Review != "review" || rows[0].Amount != 544 {
		t.Fatalf("pending refund: %+v", rows)
	}
	historyID := fmt.Sprintf("%x", sha256.Sum256(append(store[:], command[:]...)))
	if rows[0].ID != historyID {
		t.Fatalf("historical refund ID = %s, want %s", rows[0].ID, historyID)
	}
	exec(`UPDATE commerce.payment_refunds SET state='confirmed',refund_reference='re_paid' WHERE command_id=$1`, command)
	rows = read("partially_refunded", "original_lines_recorded", "shipping_blocked", 544, 0, 544)
	if len(rows) != 1 || rows[0].ID != historyID || rows[0].State != "confirmed" || rows[0].Review != "confirmed_review" || rows[0].WooID != 0 {
		t.Fatalf("unprojected refund: %+v", rows)
	}
	exec(`UPDATE commerce.payment_refunds SET state='projected',woo_refund_id=61 WHERE command_id=$1`, command)
	exec(`INSERT INTO commerce.payment_refunds(command_id,receipt_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference) VALUES($1,$2,$3,sha256('another'),544,544,'{"42":{"quantity":1,"net":544,"taxes":{}}}','external','confirmed','bank-paid')`, uuid.New(), id, f.access.UserID)
	exec(`DELETE FROM store_exit`)
	rows = read("refunded", "original_lines_recorded", "shipping_blocked", 1088, 0, 544)
	if len(rows) != 2 {
		t.Fatalf("missing refunds: %+v", rows)
	}
	for _, r := range rows {
		if r.ID == historyID && (r.WooID != 61 || r.Review != "" || r.State != "projected" || r.Reference != "re_paid") || r.ID != historyID && (r.Kind != "external" || r.Reference != "bank-paid") {
			t.Fatalf("wrong receipt: %+v", r)
		}
	}
	// Page the refund history without changing the full financial balance.
	for i, row := range rows {
		query := "?per_page=1"
		if i > 0 {
			query += "&after=" + rows[i-1].ID
		}
		var page struct {
			Data struct {
				Balance  int64                           `json:"balance_minor"`
				Refunded int64                           `json:"refunded_minor"`
				Refunds  platformhttp.Connection[refund] `json:"refunds"`
			} `json:"data"`
		}
		if err := json.Unmarshal(f.get(t, path+query, f.access, 200), &page); err != nil {
			t.Fatal(err)
		}
		r := page.Data.Refunds
		if page.Data.Balance != 0 || page.Data.Refunded != 1088 || len(r.Nodes) != 1 || r.Nodes[0].ID != row.ID || r.PageInfo.HasNextPage != (i == 0) || (i == 0 && r.PageInfo.EndCursor != row.ID) {
			t.Fatalf("wrong page: %+v", page)
		}
	}
	// Same receipt UUID in another store cannot mix captures, balances or refund history.
	otherStore := receiptRouter(t, pgtest.IsolatedPool(t))
	otherStore.capture(t, otherStore.access.StoreID, id)
	other := otherStore.get(t, path, otherStore.access, 200)
	if strings.Contains(string(other), historyID) || !strings.Contains(string(other), `"balance_minor":1088`) || !strings.Contains(string(other), `"nodes":[]`) {
		t.Fatalf("mixed tenant receipts: %s", other)
	}
}

func TestReceiptListStoreAndOrder(t *testing.T) {
	f := setupReceipt(t)
	store := f.access.StoreID
	first := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	second := uuid.MustParse("00000000-0000-4000-8000-000000000003")
	foreign := uuid.MustParse("00000000-0000-4000-8000-000000000002")
	f.capture(t, store, second)
	otherStore := receiptRouter(t, pgtest.IsolatedPool(t))
	otherStore.capture(t, otherStore.access.StoreID, foreign)
	f.capture(t, store, first)
	if _, err := f.db.Exec(t.Context(), `UPDATE commerce.payment_captures SET woo_order_id=71 WHERE id=$1`, second); err != nil {
		t.Fatal(err)
	}
	f.get(t, "", accounts.Access{}, 401)
	f.get(t, "", accounts.Access{StoreID: store, UserID: f.access.UserID, Role: "staff"}, 403)
	f.get(t, "?per_page=101", f.access, 422)
	f.get(t, "?after=invalid", f.access, 422)
	type summary struct {
		ID uuid.UUID `json:"id"`
	}
	list := func(path string) platformhttp.Connection[summary] {
		t.Helper()
		var response platformhttp.Envelope[platformhttp.Connection[summary]]
		if err := json.Unmarshal(f.get(t, path, f.access, 200), &response); err != nil {
			t.Fatal(err)
		}
		return response.Data
	}
	p := list("?per_page=1")
	if len(p.Nodes) != 1 || p.Nodes[0].ID != first || !p.PageInfo.HasNextPage || p.PageInfo.EndCursor != first.String() {
		t.Fatalf("first page: %+v", p)
	}
	p = list("?per_page=1&after=" + p.PageInfo.EndCursor)
	if len(p.Nodes) != 1 || p.Nodes[0].ID != second || p.PageInfo.HasNextPage {
		t.Fatalf("second page: %+v", p)
	}
	p = list("?woo_order_id=71")
	if len(p.Nodes) != 1 || p.Nodes[0].ID != second || p.PageInfo.HasNextPage {
		t.Fatalf("original order filter: %+v", p)
	}
}

func TestResolveReceiptByOrder(t *testing.T) {
	f := setupReceipt(t)
	store := f.access.StoreID
	path := "/by-order/71"
	if raw := f.get(t, path, f.access, 200); !strings.Contains(string(raw), `"data":null`) {
		t.Fatal(string(raw))
	}
	for i := 0; i < 2; i++ {
		id := uuid.New()
		f.capture(t, store, id)
		if _, err := f.db.Exec(t.Context(), "UPDATE commerce.payment_captures SET woo_order_id=71 WHERE id=$1", id); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if !strings.Contains(string(f.get(t, path, f.access, 200)), id.String()) {
				t.Fatal("missing receipt")
			}
			foreign := f.access
			foreign.StoreID = uuid.New()
			f.get(t, path, foreign, 200)
		}
	}
	f.get(t, path, f.access, 409)
}

// A refund of one unit is not a shipping hold on the remaining units.
// Until the order agrees with the payment, the warning must stay in place.
func TestReceiptPartialRefundShippingWarning(t *testing.T) {
	f := setupReceipt(t)
	id := uuid.New()
	f.capture(t, f.access.StoreID, id)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.db.Exec(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE commerce.payment_captures SET woo_order_id=71,original_lines='{"42":{"quantity":2,"net":1088,"taxes":{}}}' WHERE id=$1`, id)
	exec(`INSERT INTO commerce.orders(id,checkout_id,provider_reference,currency,price_decimals,total_amount,refunded_total,funds_state,order_state)
 VALUES(71,$1,$2,'USD',2,10.88,0,'paid','processing')`, id, "pi_"+id.String())
	exec(`INSERT INTO commerce.payment_refunds(command_id,receipt_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference)
 VALUES(gen_random_uuid(),$1,$2,sha256('first'),544,0,'{"42":{"quantity":1,"net":544,"taxes":{}}}','online','confirmed','re_first')`, id, f.access.UserID)
	check := func(funds, eligibility string) {
		t.Helper()
		for _, path := range []string{"/by-order/71", "/" + id.String()} {
			var response struct {
				Data struct {
					Funds       string `json:"funds"`
					Eligibility string `json:"fulfillment_eligibility"`
				}
			}
			if err := json.Unmarshal(f.get(t, path, f.access, 200), &response); err != nil {
				t.Fatal(err)
			}
			if got := response.Data; got.Funds != funds || got.Eligibility != eligibility {
				t.Fatalf("%s: got %+v, want %s / %s", path, got, funds, eligibility)
			}
		}
	}
	check("partially_refunded", "shipping_blocked")
	exec(`UPDATE commerce.payment_refunds SET state='projected',woo_refund_id=61 WHERE receipt_id=$1`, id)
	check("partially_refunded", "shipping_blocked")
	exec(`UPDATE commerce.orders SET refunded_total=5.44,funds_state='partially_refunded' WHERE id=71`)
	check("partially_refunded", "unknown")
	exec(`UPDATE commerce.orders SET fulfillment_holds='{manual_review}' WHERE id=71`)
	check("partially_refunded", "shipping_blocked")
	exec(`UPDATE commerce.orders SET fulfillment_holds='{}',order_state='completed' WHERE id=71`)
	check("partially_refunded", "unknown")
	exec(`UPDATE commerce.payment_captures SET disputes='{"dp":"open"}',dispute_revision=1 WHERE id=$1`, id)
	check("partially_refunded", "shipping_blocked")
	exec(`UPDATE commerce.payment_captures SET disputes='{"dp":"cleared"}',dispute_revision=2 WHERE id=$1`, id)
	check("partially_refunded", "unknown")
	exec(`INSERT INTO commerce.payment_refunds(command_id,receipt_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference,woo_refund_id)
 VALUES(gen_random_uuid(),$1,$2,sha256('second'),544,544,'{"42":{"quantity":1,"net":544,"taxes":{}}}','online','projected','re_second',62)`, id, f.access.UserID)
	exec(`UPDATE commerce.orders SET refunded_total=10.88,funds_state='refunded' WHERE id=71`)
	check("refunded", "shipping_blocked")
}
