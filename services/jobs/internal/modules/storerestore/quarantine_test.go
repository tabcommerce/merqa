package storerestore_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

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
