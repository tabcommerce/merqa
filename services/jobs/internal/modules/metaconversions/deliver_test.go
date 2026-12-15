package metaconversions

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"tabcommerce.io/platform/metagraph"
	"tabcommerce.io/platform/metagraph/metagraphtest"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
)

type fixture struct {
	ctx          context.Context
	s            *Service
	store, event uuid.UUID
	now          time.Time
	g            *metagraphtest.Fake
}

func setup(t *testing.T) *fixture {
	f := setupWithPool(t, pgtest.Pool(t))
	f.seedPurchase(t, f.store, 32, f.event)
	return f
}

func setupWithPool(t *testing.T, db *pgxpool.Pool) *fixture {
	t.Helper()
	key, _ := sealedbox.GenerateKey()
	q, err := riverqueue.New(db, &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{ctx: context.Background(), store: pgtest.Store(t, db), event: uuid.New(), now: time.Now().UTC().Truncate(time.Second)}
	t.Cleanup(func() {
		_, _ = db.Exec(f.ctx, "DELETE FROM river_job WHERE kind='meta_purchase' AND args->>'store_id'=$1", f.store.String())
	})
	f.g = metagraphtest.New()
	t.Cleanup(f.g.Close)
	f.g.Datasets["456"] = "own-token"
	f.s = &Service{DB: db, Key: key, Queue: q, Now: func() time.Time { return f.now }, Graph: &metagraph.Client{HTTP: f.g.HTTP()}}
	sealed, _ := key.Public().Seal([]byte("own-token"))
	f.exec(t, `INSERT INTO meta_conversion_settings(pixel_id,sealed_token,enabled,state,test_event_code) VALUES ('456', $1, true, 'active', 'TEST01')`, sealed)
	return f
}
func (f *fixture) seedPurchase(t *testing.T, store uuid.UUID, order int64, event uuid.UUID) {
	f.exec(t, `INSERT INTO commerce.orders(id,paid_at,total_amount,currency) VALUES ($1, $2, 25.50, 'USD')`, order, f.now)
	f.exec(t, `INSERT INTO commerce.order_lines(order_id,product_id,variant_id,quantity,unit_price) VALUES ($1, 2, 3, 2, 12.75)`, order)
	f.exec(t, `INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response) VALUES ($1, $2, 'order.conversion', 'completed', '{"marketing_consent":true,"event_source_url":"https://shop.test/checkout/","user_data":{"client_user_agent":"shopper-ua","client_ip_address":"198.51.100.22"}}')`, order, event)
}
func (f *fixture) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := f.s.DB.Exec(f.ctx, q, args...); err != nil {
		t.Fatal(err)
	}
}
func (f *fixture) start(t *testing.T) {
	t.Helper()
	if err := f.consume(f.store); err != nil {
		t.Fatal(err)
	}
}
func (f *fixture) deliver(t *testing.T, want, reason string) time.Duration {
	t.Helper()
	delay, err := f.s.Deliver(f.ctx, Args{StoreID: f.store, OrderID: 32})
	if err != nil {
		t.Fatal(err)
	}
	var state, why string
	if err = f.s.DB.QueryRow(f.ctx, `SELECT state,last_error FROM meta_conversion_deliveries`).Scan(&state, &why); err != nil || state != want || why != reason {
		t.Fatalf("delivery %s/%s, want %s/%s: %v", state, why, want, reason, err)
	}
	return delay
}

type transportFunc func(*http.Request) (*http.Response, error)

func (fn transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }
func TestPurchaseIsSentOnceToTheStoresDataset(t *testing.T) {
	f := setup(t)
	f.start(t)
	normal := f.g.HTTP()
	f.s.Graph.HTTP = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		resp, err := normal.Transport.RoundTrip(r)
		if err == nil {
			resp.Body.Close()
		}
		return nil, errors.New("lost answer")
	})}
	f.deliver(t, "pending", "meta_unavailable")
	f.s.Graph.HTTP = normal
	f.deliver(t, "sent", "")
	f.deliver(t, "sent", "")
	if len(f.g.Purchases) != 2 {
		t.Fatalf("posts %d", len(f.g.Purchases))
	}
	id := ""
	for _, body := range f.g.Purchases {
		e := body["data"].([]any)[0].(map[string]any)
		c := e["custom_data"].(map[string]any)
		line := c["contents"].([]any)[0].(map[string]any)
		if e["event_name"] != "Purchase" || e["action_source"] != "website" || body["test_event_code"] != "TEST01" || c["value"] != 25.5 || line["id"] != "3" {
			t.Fatal("wrong purchase")
		}
		next := e["event_id"].(string)
		if next == "" || id != "" && next != id {
			t.Fatal("unstable event ID")
		}
		id = next
	}
}
func TestTransientFailuresRetryAndRejectionsFail(t *testing.T) {
	f := setup(t)
	f.start(t)
	for _, fail := range []metagraphtest.Failure{{Status: 503, Code: 2, Times: 1}, {Status: 429, Code: 4, Times: 1}, {Status: 400, Code: 121, Times: 1, Transient: true}} {
		f.g.Fail["POST /456/events"] = fail
		delay := f.deliver(t, "pending", "meta_unavailable")
		if delay <= 0 {
			t.Fatal("no backoff")
		}
	}
	f.g.Fail["POST /456/events"] = metagraphtest.Failure{Status: 400, Code: 100, Times: 1}
	f.deliver(t, "failed", "event_rejected")
}
func TestInvalidTokenHoldsDeliveriesUntilReplaced(t *testing.T) {
	f := setup(t)
	f.start(t)
	f.g.Datasets["456"] = "revoked"
	f.deliver(t, "held", "needs_token")
	var state string
	if err := f.s.DB.QueryRow(f.ctx, `SELECT state FROM meta_conversion_settings`).Scan(&state); err != nil || state != "needs_token" {
		t.Fatal(state, err)
	}
	f.deliver(t, "held", "needs_token")
	f.g.Datasets["456"] = "own-token"
	// The API save transaction moves eligible held deliveries back to pending (API module test).
	f.exec(t, `UPDATE meta_conversion_settings SET state='active'`)
	f.exec(t, `UPDATE meta_conversion_deliveries SET state='pending'`)
	f.deliver(t, "sent", "")
}
func TestEventsPastTheAgeLimitAreSkipped(t *testing.T) {
	f := setup(t)
	f.start(t)
	f.exec(t, `UPDATE commerce.orders SET paid_at=$1`, f.now.Add(-7*24*time.Hour-time.Second))
	f.deliver(t, "skipped", "too_old")
	if len(f.g.Calls) > 0 {
		t.Fatal("old event reached Meta")
	}
}
func TestPurchaseRequiresConsentAndShopperContext(t *testing.T) {
	for _, drop := range []string{"marketing_consent", "client_user_agent", "client_ip_address", "receipt", "order"} {
		t.Run(drop, func(t *testing.T) {
			f := setup(t)
			f.start(t)
			switch drop {
			case "order":
				f.exec(t, `DELETE FROM commerce.orders`)
			case "receipt":
				f.exec(t, `DELETE FROM commerce.order_operation_receipts`)
			case "marketing_consent":
				f.exec(t, `UPDATE commerce.order_operation_receipts SET response=response-$1::text`, drop)
			default:
				f.exec(t, `UPDATE commerce.order_operation_receipts SET response=response #- ARRAY['user_data',$1::text]`, drop)
			}
			if drop == "order" {
				f.deliver(t, "skipped", "order_gone")
			} else {
				f.deliver(t, "skipped", "context_unavailable")
			}
			if len(f.g.Calls) > 0 {
				t.Fatal("purchase sent without context")
			}
		})
	}
}
func TestDeliveryRowsHoldNoShopperData(t *testing.T) {
	f := setup(t)
	f.start(t)
	f.deliver(t, "sent", "")
	var raw string
	if err := f.s.DB.QueryRow(f.ctx, `SELECT row_to_json(d)::text FROM meta_conversion_deliveries d`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"198.51.", "shopper-ua", "fb.1.", strings.Repeat("a", 64), "shop.test"} {
		if strings.Contains(raw, value) {
			t.Fatal("shopper data stored")
		}
	}
	f.exec(t, `UPDATE meta_conversion_deliveries SET updated_at=now()-interval '31 days'`)
	if err := f.s.Prune(f.ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.s.DB.QueryRow(f.ctx, `SELECT count(*) FROM meta_conversion_deliveries`).Scan(&n); err != nil || n != 0 {
		t.Fatal("sent delivery survived retention")
	}
}

func TestOneHangingStoreLeavesPurchaseWorkersForOthers(t *testing.T) {
	f := setup(t)
	f.start(t)
	hanging := setupWithPool(t, pgtest.FreshDB(t))
	slow := hanging.store
	began := make(chan struct{}, 4)
	release := make(chan struct{})
	var group sync.WaitGroup
	defer group.Wait()
	defer close(release)
	hanging.exec(t, `UPDATE meta_conversion_settings SET pixel_id='999'`)
	for id := int64(1); id <= 4; id++ {
		event := uuid.New()
		hanging.seedPurchase(t, slow, id, event)
		hanging.exec(t, `INSERT INTO meta_conversion_deliveries(event_id,order_id,event_time) VALUES ($1, $2, now())`, event, id)
	}
	normal := hanging.g.HTTP().Transport
	hanging.s.Graph.HTTP = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "/999/") {
			began <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return nil, errors.New("deadline")
		}
		return normal.RoundTrip(r)
	})}
	results := make(chan error, 4)
	ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
	defer cancel()
	for id := int64(1); id <= 4; id++ {
		group.Add(1)
		go func() { defer group.Done(); results <- hanging.s.Work(ctx, &river.Job[Args]{Args: Args{slow, id}}) }()
	}
	select {
	case <-began:
	case <-ctx.Done():
		t.Fatal("slow store did not reach Graph")
	}
	for range 3 {
		select {
		case err := <-results:
			var snooze *rivertype.JobSnoozeError
			if !errors.As(err, &snooze) {
				t.Fatalf("busy store result: %v", err)
			}
		case <-ctx.Done():
			t.Fatal("one store occupied the queue")
		}
	}
	if err := f.s.Work(ctx, &river.Job[Args]{Args: Args{f.store, 32}}); err != nil || len(f.g.Purchases) != 1 {
		t.Fatal("unrelated store could not send", err)
	}
}

func TestPurchaseContentIDsUseMetaRule(t *testing.T) {
	var p Purchase
	raw := `{"event_source_url":"https://shop.test/checkout","user_data":{"client_user_agent":"browser","client_ip_address":"192.0.2.1"},"currency":"USD","lines":[{"product_id":17,"quantity":1,"feed_ids":{"google":"gla_17","meta":"BLUE_17"}}]}`
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	event, ok := purchaseEvent(Args{}, p)
	b, _ := json.Marshal(event)
	if !ok || !strings.Contains(string(b), `"id":"BLUE_17"`) || strings.Contains(string(b), "gla_17") {
		t.Fatal(string(b))
	}
}
