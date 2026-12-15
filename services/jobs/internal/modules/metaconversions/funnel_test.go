package metaconversions

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/platform/metagraph/metagraphtest"
	"tabcommerce.io/platform/pgtest"
)

func TestFunnelDelivery(t *testing.T) {
	f := setupWithPool(t, pgtest.IsolatedPool(t))
	for i := 0; i < 3; i++ {
		f.exec(t, `INSERT INTO meta_funnel_events(event_id,visitor,priority,payload) VALUES ($1, 'visitor', 1, $2)`, fmt.Sprint(i), fmt.Sprintf(`{"event_name":"PageView","event_id":"%d"}`, i))
	}
	if err := f.s.DrainFunnel(f.ctx, f.store); err != nil {
		t.Fatal(err)
	}
	if len(f.g.Purchases) != 1 || len(f.g.Purchases[0]["data"].([]any)) != 3 {
		t.Fatalf("wrong batch: %v", f.g.Purchases)
	}
	var rows, sent int
	if err := f.s.DB.QueryRow(f.ctx, `SELECT (SELECT count(*) FROM meta_funnel_events), (SELECT sum(sent) FROM meta_funnel_daily)`).Scan(&rows, &sent); err != nil || rows != 0 || sent != 3 {
		t.Fatal(rows, sent, err)
	}
	f.exec(t, `INSERT INTO meta_funnel_events(event_id,visitor,priority,payload) VALUES ('old', 'v', 1, '{}')`)
	f.exec(t, `UPDATE meta_funnel_events SET created_at=now()-interval '25 hours'`)
	if err := f.s.DrainFunnel(f.ctx, f.store); err != nil || len(f.g.Purchases) != 1 {
		t.Fatal(err, "expired batch sent")
	}
	f.exec(t, `INSERT INTO meta_funnel_events(event_id,visitor,priority,payload,due_at,expires_at) VALUES ('expired-grant', 'v', 1, '{}', now()+interval '5 minutes', now()-interval '1 second')`)
	if err := f.s.SweepFunnel(f.ctx); err != nil || len(f.g.Purchases) != 1 {
		t.Fatal("expired grant sent", err)
	}
	if err := f.s.DB.QueryRow(f.ctx, `SELECT count(*) FROM meta_funnel_events`).Scan(&rows); err != nil || rows != 0 {
		t.Fatal("expired grant retained", rows, err)
	}
	delete(f.g.Datasets, "456")
	f.exec(t, `INSERT INTO meta_funnel_events(event_id,visitor,priority,payload) VALUES ('refused', 'v', 1, '{}')`)
	if err := f.s.DrainFunnel(f.ctx, f.store); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := f.s.DB.QueryRow(f.ctx, `SELECT state FROM meta_conversion_settings`).Scan(&state); err != nil || state != "needs_token" {
		t.Fatal(state, err)
	}
}

func TestFunnelVolume(t *testing.T) {
	if testing.Short() {
		t.Skip("PostgreSQL throughput fixture")
	}
	f := setupWithPool(t, pgtest.PristinePool(t))
	start := time.Now()
	var peak, bytes, receiptRows, receiptBytes, counterBytes int
	for batch := 0; batch < 100; batch++ {
		// Each drain replaces the entire queue. Reclaim dead tuples between
		// batches instead of waiting for the background autovacuum cycle.
		f.exec(t, "VACUUM meta_funnel_events, meta_funnel_receipts")
		if _, err := f.s.DB.Exec(f.ctx, `SELECT meta_funnel_enqueue(k,k,1,jsonb_build_object('event_id',k,'event_name','PageView','event_time',extract(epoch from now())::bigint,'event_source_url','https://shop.test/','action_source','website','user_data',jsonb_build_object('client_ip_address','192.0.2.1','client_user_agent','fixture browser','fbp','fb.1.1790000000000.'||i))) FROM generate_series(1,1000) i CROSS JOIN LATERAL (SELECT encode(sha256(convert_to((i+$1::integer)::text,'UTF8')),'hex') AS k) ids`, batch*1000); err != nil {
			t.Fatal(err)
		}
		if batch == 99 {
			if err := f.s.DB.QueryRow(f.ctx, `SELECT count(*),sum(pg_column_size(e)) FROM meta_funnel_events e`).Scan(&peak, &bytes); err != nil {
				t.Fatal(err)
			}
			if err := f.s.DB.QueryRow(f.ctx, `SELECT count(*),sum(pg_column_size(r)) FROM meta_funnel_receipts r`).Scan(&receiptRows, &receiptBytes); err != nil {
				t.Fatal(err)
			}
			if err := f.s.DB.QueryRow(f.ctx, `SELECT sum(pg_column_size(d)) FROM meta_funnel_daily d`).Scan(&counterBytes); err != nil {
				t.Fatal(err)
			}
		}
		if err := f.s.DrainFunnel(f.ctx, f.store); err != nil {
			t.Fatal(err)
		}
	}
	var sent, remaining int
	if err := f.s.DB.QueryRow(f.ctx, `SELECT sum(sent),(SELECT count(*) FROM meta_funnel_events) FROM meta_funnel_daily`).Scan(&sent, &remaining); err != nil || sent != 100000 || remaining != 0 {
		t.Fatal(sent, remaining, err)
	}
	if peak != 1000 || len(f.g.Purchases) != 100 {
		t.Fatal(peak, len(f.g.Purchases))
	}
	t.Logf("100000 views: %d pending (%d tuple bytes), %d ID receipts (%d tuple bytes), one counter (%d bytes), %d total tuple bytes, %d Graph requests, %s", peak, bytes, receiptRows, receiptBytes, counterBytes, bytes+receiptBytes+counterBytes, len(f.g.Purchases), time.Since(start))
}

func TestFunnelRetryExhaustionAndDedup(t *testing.T) {
	f := setup(t)
	enqueue := func(id string) bool {
		t.Helper()
		var ok bool
		if err := f.s.DB.QueryRow(f.ctx, "SELECT meta_funnel_enqueue($1,'v',1,jsonb_build_object('event_id',$1::text,'event_name','PageView'))", id).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !enqueue("stable") {
		t.Fatal("initial observation refused")
	}
	f.g.Fail["POST /456/events"] = metagraphtest.Failure{Status: 503, Code: 2, Transient: true, Times: 1}
	if err := f.s.DrainFunnel(f.ctx, f.store); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.s.DB.QueryRow(f.ctx, `SELECT attempts FROM meta_funnel_events WHERE event_id='stable' AND due_at>now()`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	f.exec(t, `UPDATE meta_funnel_events SET due_at=now()`)
	if err := f.s.DrainFunnel(f.ctx, f.store); err != nil || len(f.g.Purchases) != 1 || enqueue("stable") {
		t.Fatal("duplicate after send", err)
	}
	if !enqueue("exhausted") {
		t.Fatal("second event refused")
	}
	f.exec(t, `UPDATE meta_funnel_events SET attempts=5`)
	if err := f.s.DrainFunnel(f.ctx, f.store); err != nil {
		t.Fatal(err)
	}
	if err := f.s.DB.QueryRow(f.ctx, `SELECT count(*) FROM meta_funnel_events`).Scan(&n); err != nil || n != 0 || len(f.g.Purchases) != 1 {
		t.Fatal(n, err)
	}
	delete(f.g.Datasets, "456")
	enqueue("bad-token")
	if err := f.s.DrainFunnel(f.ctx, f.store); err != nil || enqueue("after-rejection") {
		t.Fatal("revoked store admitted events", err)
	}
}
func TestSlowFunnelLeavesOtherStoresPurchaseFree(t *testing.T) {
	f := setup(t)
	f.start(t)
	other := setupWithPool(t, pgtest.FreshDB(t))
	other.exec(t, `UPDATE meta_conversion_settings SET pixel_id='789'`)
	other.exec(t, "SELECT meta_funnel_enqueue('slow','v',1,'{}')")
	transport := f.g.HTTP().Transport
	entered, release := make(chan struct{}), make(chan struct{})
	other.s.Graph.HTTP = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/789/events") {
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return nil, errors.New("fixture timeout")
		}
		return transport.RoundTrip(r)
	})}
	done := make(chan error, 1)
	go func() { done <- other.s.DrainFunnel(other.ctx, other.store) }()
	defer func() { close(release); <-done }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("funnel never started")
	}
	f.deliver(t, "sent", "")
	if len(f.g.Purchases) != 1 {
		t.Fatal("purchase delayed by funnel")
	}
}
