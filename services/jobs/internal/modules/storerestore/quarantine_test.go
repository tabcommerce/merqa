package storerestore_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	domain "tabcommerce.io/domain/commerce/replenishment"
	"tabcommerce.io/jobs/internal/modules/replenishment"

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
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	ctx := t.Context()
	dst := pgtest.PristinePool(t)
	f := sourceFixture(t)
	if _, err := f.db.Exec(ctx, `
 UPDATE commerce.purchase_settings SET enrolling=true, notices=true, charging=true;
 INSERT INTO commerce.purchase_plans(id,product_id,market_id,currency,current_version,enrolling)
 VALUES('11111111-0000-0000-0000-000000000001',1,'US','USD',1,true);
 INSERT INTO commerce.purchase_plan_versions(plan_id,version,weeks,discount_bps,shipping_method,terms,terms_translations)
 SELECT id,1,4,1000,'standard','terms','{"fr_FR":"Conditions de livraison"}' FROM commerce.purchase_plans;
 INSERT INTO commerce.purchase_contracts(id,customer_id,plan_id,plan_version,quantity,address,timezone,anchor_date,local_time,weeks,next_due_at,status)
 SELECT gen_random_uuid(),1,id,1,1,'{}','UTC',current_date,'09:00',4,now()-interval '1 minute','active' FROM commerce.purchase_plans;
 INSERT INTO commerce.recurring_authorizations(contract_id,version,terms,locale,unit_cap,shipping_cap,total_cap,displayed_terms)
 SELECT id,1,'terms','fr_FR',3599,0,3599,'Conditions de livraison' FROM commerce.purchase_contracts;
 INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status)
 SELECT id,2,next_due_at,version,1,'scheduled' FROM commerce.purchase_contracts;
 UPDATE commerce.purchase_cycles SET intent='{"secret":"never replay"}',lease_id=gen_random_uuid(),lease_until=now(),next_check_at=now(),notice_receipt='private notice receipt';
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
	checkPurchaseArchive(t, f.archive)
	// After the snapshot the customer cancels on the original host. The
	// destination can see neither the revocation nor the cancellation.
	if _, err := f.db.Exec(ctx, `
UPDATE commerce.purchase_contracts SET status='cancelled',next_due_at=NULL,version=version+1;
UPDATE commerce.recurring_authorizations SET revoked_at=now();
UPDATE commerce.purchase_cycles SET status='skipped',next_check_at=NULL WHERE admitted_at IS NULL;
INSERT INTO commerce.purchase_events(contract_id,version,kind,actor)
 SELECT id,version,'cancelled','customer' FROM commerce.purchase_contracts;`); err != nil {
		t.Fatal(err)
	}
	if err := f.restore(ctx, dst); err != nil {
		t.Fatal(err)
	}
	if err := storearchive.Open(ctx, dst, f.id.String(), false); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.Exec(ctx, "UPDATE commerce.purchase_settings SET charging=true"); err == nil {
		t.Fatal("stale backup was allowed to resume charges")
	}
	var calls atomic.Int32
	var workers errgroup.Group
	for _, pool := range []*pgxpool.Pool{f.db, dst} {
		workers.Go(func() error {
			worker := replenishment.Worker{
				DB: pool,
				Renewal: func(context.Context, pgx.Tx, uuid.UUID, int32, bool) (domain.Result, error) {
					calls.Add(1)
					return domain.Result{}, nil
				},
				Send: func(context.Context, replenishment.Notice) (string, error) { calls.Add(1); return "", nil },
				Wake: func(context.Context) { calls.Add(1) },
			}
			return worker.Sweep(ctx)
		})
	}
	if err := workers.Wait(); err != nil || calls.Load() != 0 {
		t.Fatal("stale schedule executed", calls.Load(), err)
	}
	var safe bool
	for _, pool := range []*pgxpool.Pool{f.db, dst} {
		if err := pool.QueryRow(ctx, `SELECT (SELECT count(*)=1 FROM commerce.purchase_attempts)
 AND (SELECT count(*)=2 FROM commerce.purchase_cycles)
 AND NOT EXISTS(SELECT FROM commerce.orders)
 AND NOT EXISTS(SELECT FROM commerce.payment_outbox)`).Scan(&safe); err != nil || !safe {
			t.Fatal("new payment or order on host", err)
		}
	}
	if err := f.db.QueryRow(ctx, `SELECT c.status='cancelled' AND a.revoked_at IS NOT NULL AND y.status='skipped'
 FROM commerce.purchase_contracts c JOIN commerce.recurring_authorizations a ON c.id=a.contract_id
 JOIN commerce.purchase_cycles y ON y.contract_id=c.id AND y.cycle=2`).Scan(&safe); err != nil || !safe {
		t.Fatal("source lost cancellation", err)
	}
	if err := dst.QueryRow(ctx, `SELECT quarantined AND NOT charging AND NOT enrolling AND NOT notices
 AND NOT EXISTS(SELECT FROM commerce.purchase_events WHERE kind='cancelled')
 AND EXISTS(SELECT FROM commerce.recurring_authorizations WHERE revoked_at IS NULL AND locale='fr_FR'
            AND terms='terms' AND displayed_terms='Conditions de livraison')
 AND EXISTS(SELECT FROM commerce.purchase_plan_versions WHERE terms_translations->>'fr_FR'='Conditions de livraison')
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
	if !bytes.Contains(logs.Bytes(), []byte("store open")) {
		t.Fatal("restore log not captured")
	}
	for _, marker := range []string{"never replay", "private notice receipt", "pm_private", "cus_private", "pi_paid"} {
		if bytes.Contains(logs.Bytes(), []byte(marker)) {
			t.Fatal("private data in restore log")
		}
	}
}

func checkPurchaseArchive(t *testing.T, path string) {
	t.Helper()
	archive, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	found := false
	for _, part := range archive.File {
		r, err := part.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("never replay")) || bytes.Contains(data, []byte("private notice receipt")) {
			t.Fatal("transient secret in archive", part.Name)
		}
		if bytes.Contains(data, []byte("purchase_cycles")) && bytes.Contains(data, []byte("scheduled")) {
			found = true
			if bytes.Contains(data, []byte("pm_private")) || bytes.Contains(data, []byte("cus_private")) {
				t.Fatal("payment authority in merchant commerce data")
			}
		}
	}
	if !found {
		t.Fatal("archive omitted scheduled purchase")
	}
}
