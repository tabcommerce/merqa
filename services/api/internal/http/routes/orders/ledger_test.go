package orders

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	routes "tabcommerce.io/api/internal/http/routes/paymentledger"
	"tabcommerce.io/api/internal/modules"
	ledger "tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/api/internal/svc"
	jobs "tabcommerce.io/jobs/testdata/checkout"
	p "tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/wake"
)

func TestAdminOrderRefundThroughPaymentsAndJobs(t *testing.T) {
	for _, provider := range []string{"stripe", "paypal", "cod", "idle-stripe"} {
		t.Run(provider, func(t *testing.T) {
			idle := provider == "idle-stripe"
			if idle {
				provider = "stripe"
			}
			s := newSite(t)
			id, line := s.place(1)
			var rateID int64
			if err := s.db.QueryRow(t.Context(), `SELECT id FROM commerce.tax_rates WHERE name='VAT'`).Scan(&rateID); err != nil {
				t.Fatal(err)
			}
			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := s.db.Exec(t.Context(), sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			checkout, receipt := uuid.New(), uuid.New()
			exec(`UPDATE commerce.orders SET checkout_id=$2,provider_reference='pi_capture',funds_state='captured',payment_method=$3 WHERE id=$1`, id, checkout, provider)
			exec(`INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,woo_order_id,original_lines,order_version,currency_scale,provider_order)
 VALUES($1,'native',$2,1,1,$3,'test',$4,1,'pi_capture','EUR',2380,$5,$6::jsonb,1,2,CASE WHEN $3='paypal' THEN 'ORDER' END)`, receipt, checkout.String(), provider, "acct_"+strings.ReplaceAll(s.store.String(), "-", ""), id, fmt.Sprintf(`{"%d":{"quantity":1,"net":2000,"taxes":{"%d":380}}}`, line, rateID))
			t.Cleanup(func() {
				for _, table := range []string{"payment_outbox", "payment_refunds", "payment_captures", "payment_grants"} {
					if _, err := s.db.Exec(context.Background(), "DELETE FROM commerce."+table); err != nil {
						t.Error(err)
					}
				}
			})
			if provider != "cod" {
				exec(`INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed) VALUES($1,'test',1,'native',$2,'fixture')`, provider, "acct_"+strings.ReplaceAll(s.store.String(), "-", ""))
			}
			if provider == "cod" {
				exec(`INSERT INTO commerce.order_shipping_lines(order_id,method_title,amount,tax) VALUES($1,'Tracked',3,0)`, id)
				exec(`UPDATE commerce.orders SET total_amount=26.80 WHERE id=$1`, id)
				exec(`UPDATE commerce.payment_captures SET captured_minor=2680,original_lines=original_lines || (SELECT jsonb_object_agg('shipping:'||s.id::text,jsonb_build_object('quantity',0,'net',300,'taxes','{}'::jsonb)) FROM commerce.order_shipping_lines s WHERE s.order_id=$1 AND amount=3) WHERE id=$2`, id, receipt)
			}
			detail, _, err := (ledger.ReceiptReader{DB: s.db}).ByOrder(t.Context(), s.store, id, "", 10)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := json.Marshal(detail.OriginalLines[fmt.Sprint(line)])
			if !strings.Contains(string(body), `"kind":"product"`) || !strings.Contains(string(body), `"name":`) {
				t.Fatalf("receipt line: %s", body)
			}
			if provider == "cod" {
				found := false
				for _, original := range detail.OriginalLines {
					if original.Kind == "shipping" && original.Name == "Tracked" {
						found = true
					}
				}
				if !found {
					t.Fatal("missing shipping receipt metadata")
				}
			}
			const roles = "../../../../../../db/roles/"
			apiDB := roletest.Committed(t, s.db, roles+"api.sql", "refundapi_")
			cashDB := roletest.Committed(t, s.db, roles+"payments.sql", "refundpay_")
			jobsDB := roletest.Committed(t, s.db, roles+"jobs.sql", "refundjobs_")
			timer := wake.New(0)
			if idle {
				reader, writer, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				done := make(chan struct{})
				go func() { defer close(done); wake.ReadWorkPipe(reader, timer.NotifyWork) }()
				t.Cleanup(func() { writer.Close(); <-done; reader.Close() })
				cfg := cashDB.Config()
				cfg.BeforeConnect = func(_ context.Context, c *pgx.ConnConfig) error {
					wake.TraceWork(c, wake.NewCommitTracer(nil), func() { _, _ = writer.Write([]byte{1}) })
					return nil
				}
				cashDB, err = pgxpool.NewWithConfig(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(cashDB.Close)
			}
			public, key, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatal(err)
			}
			account := &merchantRefunds{t: t, checkout: checkout.String(), state: p.RefundPending}
			mux := http.NewServeMux()
			mux.Handle("POST "+ledger.AdminRefundPath, routes.RefundIntent(cashDB, public))
			mux.Handle("POST /internal/jobs/refund-recheck", routes.RefundRecheck(cashDB, account.resolve))
			cash := httptest.NewServer(mux)
			t.Cleanup(cash.Close)
			address := strings.TrimPrefix(cash.URL, "http://")
			client, err := ledger.NewAdminClient(address, base64.StdEncoding.EncodeToString(key.Seed()))
			if err != nil {
				t.Fatal(err)
			}
			service := modules.New(&svc.ServiceContext{DB: apiDB, Now: time.Now, Logger: slog.New(slog.DiscardHandler), Config: svc.Config{PaymentRefunds: client, PreviewOrigin: "https://{token}.preview.example"}})
			router := chi.NewRouter()
			api := humachi.New(router, huma.DefaultConfig("test", "1"))
			NewHandler(service.Orders).Register(api)
			if idle {
				routes.RegisterAdmin(api, client)
			}
			s.router = router
			amount := "23.80"
			submit := func(key string) {
				t.Helper()
				s.want(s.call(s.owner, "POST", fmt.Sprintf("/api/v1/orders/%d/refunds", id), fmt.Sprintf(`{"amount":%q,"items":[{"id":%d,"quantity":1}],"restock":true,"refund_payment":%t,"idempotency_key":%q}`, amount, line, provider != "cod", key)), 200, "")
			}
			recheck := func(wantDone bool) {
				t.Helper()
				var event uuid.UUID
				var digest string
				wake := uuid.NewString()
				err := s.db.QueryRow(t.Context(), `UPDATE commerce.payment_outbox SET state='working',job_id=1,due_at=now()+interval '1 minute',wake_hash=sha256(convert_to($1,'UTF8')) WHERE topic='payment.recheck' AND NOT recheck_resolved RETURNING event_id,digest`, wake).Scan(&event, &digest)
				if err != nil {
					t.Fatal(err)
				}
				err = jobs.RecheckRefund(t.Context(), jobsDB, address, s.store, event, digest, wake)
				if err == nil {
					exec(`UPDATE commerce.payment_outbox SET state='done' WHERE event_id=$1 AND recheck_resolved`, event)
				}
				if (err == nil) != wantDone {
					t.Fatalf("recheck done=%t: %v", wantDone, err)
				}
			}
			stock := func(want int) {
				t.Helper()
				if got := s.count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id=$1`, s.shirt); got != want {
					t.Fatalf("stock %d want %d", got, want)
				}
			}
			if provider == "cod" {
				for _, r := range []struct {
					amount   string
					shipping bool
				}{{"0.30", false}, {"2.97", true}} {
					body := fmt.Sprintf(`{"amount":%q,"restock":false,"refund_payment":false,"refund_shipping":%t,"idempotency_key":%q}`, r.amount, r.shipping, uuid.NewString())
					s.want(s.call(s.owner, "POST", fmt.Sprintf("/api/v1/orders/%d/refunds", id), body), 200, "")
					recheck(true)
				}
				if s.count(`SELECT count(*) FROM commerce.order_shipping_sales WHERE order_id=$1 AND refunded_total=3`, id) != 1 {
					t.Fatal("shipping balance not exhausted")
				}
				amount = "23.53"
			}
			if idle {
				account.sent = make(chan time.Time, 2)
				t.Cleanup(func() {
					if account.writes != 1 {
						t.Errorf("provider received %d refunds", account.writes)
					}
				})
				jobs.IdleRefundRuntime(t, jobsDB, address, timer)
				path := fmt.Sprintf("/api/v1/payment-receipts/%s/refunds", receipt)
				body := fmt.Sprintf(`{"command_id":%q,"kind":"online","currency":"EUR","lines":{"%d":{"quantity":1,"net":2000,"taxes":{"%d":380}}}}`, uuid.NewString(), line, rateID)
				start := time.Now()
				for range 2 {
					s.want(s.call(s.owner, "POST", path, body), 200, "")
				}
				select {
				case sent := <-account.sent:
					if elapsed := sent.Sub(start); elapsed > time.Second {
						t.Fatalf("provider dispatch took %s", elapsed)
					} else {
						t.Logf("provider received refund after %s", elapsed)
					}
				case <-time.After(time.Until(start.Add(time.Second))):
					t.Fatal("idle refund missed provider dispatch deadline")
				}
				return
			}
			key1 := uuid.NewString()
			submit(key1)
			submit(key1)
			stock(7)
			if provider != "cod" {
				recheck(false)
				stock(7)
				account.state = p.RefundFailed
				recheck(true)
				stock(7)
				key1 = uuid.NewString()
				submit(key1)
				account.state = p.RefundSucceeded
				recheck(false)
				stock(7)
			}
			recheck(true)
			submit(key1)
			stock(8)
			if s.count(`SELECT count(*) FROM commerce.order_refunds WHERE order_id=$1 AND amount=$2::numeric AND restocked`, id, amount) != 1 {
				t.Fatal("missing confirmed refund")
			}
			if provider == "cod" && (account.writes != 0 || s.count(`SELECT count(*) FROM commerce.payment_refunds WHERE state='projected' AND refund_reference IS NULL`) != 3) {
				t.Fatal("manual refund not projected")
			}
			if provider != "cod" && account.writes != 2 {
				t.Fatalf("provider received %d writes", account.writes)
			}
		})
	}
}

func TestDisputeAttentionFollowsOriginalPayment(t *testing.T) {
	s := newSite(t)
	id, _ := s.place(1)
	checkout := uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE commerce.orders SET checkout_id=$2,provider_reference='pi_capture',funds_state='captured',payment_method='stripe' WHERE id=$1`, id, checkout)
	exec(`INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,woo_order_id,disputes)
	 VALUES($1,'native',$2,1,1,'stripe','test','acct_example',1,'pi_capture','EUR',2380,$3,'{"dp_a":"open"}')`, uuid.New(), checkout.String(), id)
	path := fmt.Sprintf("/api/v1/orders/%d", id)
	read := func() []any {
		a, _ := s.want(s.call(s.owner, "GET", path, ""), 200, "").data()["payment_attention"].([]any)
		return a
	}
	issue := func() map[string]any {
		t.Helper()
		a := read()
		if len(a) != 1 {
			t.Fatalf("expected one dispute: %v", a)
		}
		return a[0].(map[string]any)
	}
	open := issue()
	if open["code"] != "dispute_open" || open["provider"] != "stripe" || open["payment_url"] != "https://dashboard.stripe.com/test/payments/pi_capture" || open["can_dismiss"] != false {
		t.Fatal(open)
	}
	s.want(s.call(s.owner, "POST", path+"/payment-attention/"+open["id"].(string)+"/handle", ""), 409, "payment_attention_conflict")
	exec(`UPDATE commerce.orders SET checkout_id=$2 WHERE id=$1`, id, uuid.New())
	if got := issue(); got["payment_url"] != "" {
		t.Fatalf("linked to a different purchase: %v", got)
	}
	exec(`UPDATE commerce.orders SET checkout_id=$2 WHERE id=$1`, id, checkout)
	exec(`UPDATE commerce.payment_captures SET disputes='{"dp_a":"lost","dp_b":"review"}' WHERE woo_order_id=$1`, id)
	if issue()["code"] != "dispute_open" {
		t.Fatal("another dispute is still open")
	}
	exec(`UPDATE commerce.payment_captures SET disputes='{"dp_a":"lost","dp_b":"cleared"}' WHERE woo_order_id=$1`, id)
	if issue()["code"] != "dispute_lost" {
		t.Fatal("lost dispute still asks for a response")
	}
	exec(`UPDATE commerce.payment_captures SET disputes='{"dp_a":"cleared","dp_b":"cleared"}' WHERE woo_order_id=$1`, id)
	if len(read()) != 0 {
		t.Fatal("cleared dispute still shown")
	}
}
