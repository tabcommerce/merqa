package feeds

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
)

func (f *reclaimFixture) fakeR2(handler http.HandlerFunc) {
	server := httptest.NewTLSServer(handler)
	f.t.Cleanup(server.Close)
	f.svc.Objects = assetstore.NewR2ThemeObjects(assetstore.R2{Endpoint: server.URL, HTTP: server.Client(), Bucket: "private", AccessKeyID: "fixture", SecretAccessKey: "fixture"})
}
func TestFeedLostCollectorSessionStopsBeforeNextDelete(t *testing.T) {
	f := newReclaimFixture(t)
	f.unlink()
	cfg := f.db.Config()
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	f.svc.DB = pool
	f.svc.Queries = sqlc.New(pool)
	var pid int
	if err := pool.QueryRow(t.Context(), "select pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	second := f.object
	second[15] ^= 1
	f.exec(`INSERT INTO product_feed_reclaims(object_id,file_hash,attempted_at) VALUES ($1, $2, clock_timestamp())`, second, f.digest)
	var deletes int
	f.fakeR2(func(w http.ResponseWriter, r *http.Request) {
		deletes++
		if deletes == 1 {
			if pool.Stat().AcquiredConns() != 0 {
				t.Error("collector retained session")
			}
			f.exec("SELECT pg_terminate_backend($1,1000)", pid)
			f.addLink("meta", uuid.New())
			f.exec(`UPDATE product_feed_links SET object_id=$1`, second)
		}
		w.WriteHeader(204)
	})
	// The pool can reconnect transparently. Either way, re-evaluate each ticket.
	_ = f.svc.reclaim(t.Context())
	if err := f.svc.reclaim(t.Context()); err != nil || deletes != 1 {
		t.Fatal("collector issued stale DELETE", deletes, err)
	}
}
func TestFeedReclaimRoundMetrics(t *testing.T) {
	f := newReclaimFixture(t)
	f.unlink()
	var logs bytes.Buffer
	f.svc.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	f.fakeR2(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	if err := f.svc.reclaim(t.Context()); err == nil {
		t.Fatal("expected failed DELETE")
	}
	type round struct {
		Msg                          string
		Lane                         int32
		Processed, Succeeded, Failed int
		Calls                        int   `json:"delete_attempts"`
		Micros                       int64 `json:"delete_total_us"`
	}
	dec := json.NewDecoder(&logs)
	for lane := int32(0); lane < 2; lane++ {
		var row round
		if err := dec.Decode(&row); err != nil {
			t.Fatal(err)
		}
		if row.Msg != "feed reclaim round" || row.Lane != lane {
			t.Fatal(row)
		}
		if lane == feedSlot(f.object) {
			if row.Processed != 1 || row.Failed != 1 || row.Succeeded != 0 || row.Calls != 1 || row.Micros <= 0 {
				t.Fatal(row)
			}
		} else if row.Processed != 0 || row.Calls != 0 {
			t.Fatal(row)
		}
	}
	if dec.More() {
		t.Fatal("unexpected per-object logs")
	}
}

func TestFeedCollectorSeesReferenceAddedAfterListing(t *testing.T) {
	f := newReclaimFixture(t)
	f.unlink()
	second := f.object
	second[15] ^= 1
	f.exec(`INSERT INTO product_feed_reclaims(object_id,file_hash,attempted_at) VALUES ($1, $2, clock_timestamp())`, second, f.digest)
	var calls int
	f.fakeR2(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if !strings.Contains(r.URL.Path, f.object.String()) {
			t.Errorf("referenced object deleted: %s", r.URL.Path)
		}
		f.exec(`INSERT INTO product_feed_links(destination,market_id,language,token_hash,sealed_token,object_id,file_hash) VALUES ('meta', 'us', 'en', sha256($1::uuid::text::bytea), 'x', $1, $2)`, second, f.digest)
		w.WriteHeader(http.StatusNoContent)
	})
	if err := f.svc.reclaim(t.Context()); err != nil || calls != 1 {
		t.Fatal("stale reference check", calls, err)
	}
}

func TestFeedDeleteOutsideDatabase(t *testing.T) {
	f := newReclaimFixture(t)
	f.unlink()
	var old uuid.UUID
	if err := f.db.QueryRow(t.Context(), "SELECT ticket FROM product_feed_reclaims").Scan(&old); err != nil {
		t.Fatal(err)
	}
	f.fakeR2(func(w http.ResponseWriter, r *http.Request) {
		var locks int
		if err := f.db.QueryRow(r.Context(), `SELECT count(*) FROM pg_locks WHERE locktype='advisory' AND classid=704131994 AND objid=hashtext($1::text)::oid AND granted`, f.object.String()).Scan(&locks); err != nil || locks != 0 {
			t.Errorf("DELETE with object locks: %d %v", locks, err)
		}
		if n, err := f.svc.Queries.ConsumeFeedReservations(r.Context(), []uuid.UUID{old}); err != nil || n != 0 {
			t.Errorf("stale publisher: %d %v", n, err)
		}
		if rows, err := f.svc.Queries.ListFeedReclaims(r.Context(), feedSlot(f.object)); err != nil || len(rows) != 0 {
			t.Errorf("claim still available: %v %v", rows, err)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	if err := f.svc.reclaim(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestFeedDeleteLeaseExpiresAfterLostAck(t *testing.T) {
	f := newReclaimFixture(t)
	f.unlink()
	ctx := t.Context()
	q := f.svc.Queries
	rows, err := q.ListFeedReclaims(ctx, feedSlot(f.object))
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	row := rows[0]
	claims, err := q.ClaimFeedReclaims(ctx, feedSlot(f.object))
	if err != nil || len(claims) != 1 || claims[0].Ticket == row.Ticket {
		t.Fatal(claims, err)
	}
	claim := claims[0]
	if n, err := q.ConsumeFeedReservations(ctx, []uuid.UUID{row.Ticket, claim.Ticket}); err != nil || n != 0 {
		t.Fatal("delete lease became publishable", n, err)
	}
	if err := f.svc.Objects.DeleteFeed(ctx, row.ObjectID, row.FileHash); err != nil {
		t.Fatal(err)
	}
	// Crash after deleting the object, before recording the result.
	f.exec("UPDATE product_feed_reclaims SET attempted_at=now() WHERE ticket=$1", claim.Ticket)
	if err := f.svc.reclaim(ctx); err != nil {
		t.Fatal(err)
	}
	f.removed()
}
