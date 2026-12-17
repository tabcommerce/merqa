package storerestore_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/jobs/internal/modules/cdnpurge"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/jobs/storearchive"
	"tabcommerce.io/platform/hostsignal"
	"tabcommerce.io/platform/pgtest"
)

func TestOutboundHeldUntilOpen(t *testing.T) {
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	f := sourceFixture(t)
	f.export(t)
	if err := f.restore(ctx, db); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	host := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(204) }))
	defer host.Close()
	client, err := hostsignal.New(host.URL, "test-secret", host.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(db)
	sender := cdnpurge.Service{Queries: q, Host: client, Open: q.CDNPurgeStoreOpen}
	if _, err = db.Exec(ctx, "INSERT INTO commerce.cdn_purge_outbox DEFAULT VALUES"); err != nil {
		t.Fatal(err)
	}
	if ran, err := sender.Deliver(ctx); err != nil || ran || requests.Load() != 0 {
		t.Fatalf("held delivery: %v %v", ran, err)
	}
	listener, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Release()
	if _, err = listener.Exec(ctx, `LISTEN "public.river_insert"; LISTEN merqa_cdn_purge`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := storearchive.Open(ctx, db, f.id.String(), true); err != nil {
			t.Fatal(err)
		}
	}
	deadline, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	signals := map[string]bool{}
	for range 2 {
		n, err := listener.Conn().WaitForNotification(deadline)
		if err != nil {
			t.Fatal("missing committed restore wake", err)
		}
		signals[n.Channel] = true
		if n.Channel == "public.river_insert" {
			var payload struct{ Queue string }
			if err := json.Unmarshal([]byte(n.Payload), &payload); err != nil || payload.Queue != "periodic" {
				t.Fatal("unexpected River wake", n.Payload, err)
			}
		}
	}
	if !signals["public.river_insert"] || !signals["merqa_cdn_purge"] {
		t.Fatal("missing committed wake", signals)
	}
	for range 2 {
		if ran, err := sender.Deliver(ctx); err != nil || !ran {
			t.Fatalf("opened delivery: %v %v", ran, err)
		}
	}
	var jobs int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM river_job WHERE kind='cdn_purge'").Scan(&jobs); err != nil || jobs != 1 || requests.Load() != 2 {
		t.Fatalf("jobs=%d requests=%d error=%v", jobs, requests.Load(), err)
	}
}

func TestRestoreNeverReopensAutomaticCharges(t *testing.T) {
	ctx := t.Context()
	dst := pgtest.PristinePool(t)
	f := sourceFixture(t)
	if _, err := f.db.Exec(ctx, `
 UPDATE commerce.purchase_settings SET enrolling=true, notices=true, charging=true;
 INSERT INTO commerce.purchase_plans(id,product_id,market_id,currency,current_version,enrolling)
 VALUES('11111111-0000-0000-0000-000000000001',1,'US','USD',1,true);
 INSERT INTO commerce.purchase_plan_versions(plan_id,version,weeks,discount_bps,shipping_method,terms)
 SELECT id,1,4,1000,'standard','terms' FROM commerce.purchase_plans;
 INSERT INTO commerce.purchase_contracts(id,customer_id,plan_id,plan_version,quantity,address,timezone,anchor_date,local_time,weeks,next_due_at,status)
 SELECT gen_random_uuid(),1,id,1,1,'{}','UTC',current_date,'09:00',4,now()+interval '4 weeks','active' FROM commerce.purchase_plans;
 INSERT INTO commerce.recurring_authorizations(contract_id,version,terms,locale,unit_cap,shipping_cap,total_cap)
 SELECT id,1,'terms','en',3599,0,3599 FROM commerce.purchase_contracts;
 INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status)
 SELECT id,2,next_due_at,version,1,'scheduled' FROM commerce.purchase_contracts;
 UPDATE commerce.purchase_cycles SET intent='{"secret":"never replay"}',lease_id=gen_random_uuid(),lease_until=now(),notice_receipt='receipt';
 INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,admitted_at)
 SELECT id,1,now(),version,1,'paid',now() FROM commerce.purchase_contracts;
 INSERT INTO commerce.purchase_attempts(contract_id,cycle,attempt,provider_ref,status,admitted_at)
 SELECT id,1,1,'pi_paid','captured',now() FROM commerce.purchase_contracts;
 INSERT INTO commerce.recurring_bindings(contract_id,authorization_version,source,merchant,mode,connection_generation,customer_ref,method_ref)
 SELECT id,1,'native','acct','test',1,'cus_private','pm_private' FROM commerce.purchase_contracts;
 INSERT INTO commerce.purchase_events(contract_id,version,kind,actor)
 SELECT id,1,'activated','payments' FROM commerce.purchase_contracts;`); err != nil {
		t.Fatal(err)
	}
	f.export(t)
	if err := f.restore(ctx, dst); err != nil {
		t.Fatal(err)
	}
	if err := storearchive.Open(ctx, dst, f.id.String(), false); err != nil {
		t.Fatal(err)
	}
	var safe bool
	if err := dst.QueryRow(ctx, `SELECT quarantined AND NOT charging AND NOT enrolling AND NOT notices
 AND EXISTS(SELECT FROM commerce.purchase_contracts WHERE status='paused' AND block_reason='restore')
 AND EXISTS(SELECT FROM commerce.purchase_cycles WHERE status='blocked' AND block_reason='restore'
            AND intent IS NULL AND notice_receipt IS NULL AND lease_id IS NULL AND lease_until IS NULL)
 AND EXISTS(SELECT FROM commerce.recurring_bindings WHERE method_ref='pm_private')
 AND EXISTS(SELECT FROM commerce.purchase_events WHERE published_at IS NOT NULL AND mail_done_at IS NOT NULL)
 AND EXISTS(SELECT FROM commerce.purchase_attempts WHERE status='captured' AND provider_ref='pi_paid')
 FROM commerce.purchase_settings`).Scan(&safe); err != nil || !safe {
		t.Fatal("renewal quarantine missing", err)
	}
	fresh := pgtest.PristinePool(t)
	if err := storearchive.Restore(ctx, fresh, uuid.NewString(), f.archive, f.key, f.key, nil, nil, true); err != nil {
		t.Fatal(err)
	}
	if err := fresh.QueryRow(ctx, `SELECT quarantined AND NOT EXISTS(SELECT FROM commerce.recurring_bindings)
    AND EXISTS(SELECT FROM commerce.purchase_attempts WHERE status='captured') FROM commerce.purchase_settings`).Scan(&safe); err != nil || !safe {
		t.Fatal("a copy must keep receipts without payment authority", err)
	}
}
