package feeds

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/assetstore"
)

func (f *reclaimFixture) loseSession(object uuid.UUID) error {
	var killed bool
	return f.db.QueryRow(context.Background(), `SELECT pg_terminate_backend(pid,1000) FROM pg_locks
 WHERE locktype='advisory' AND classid=704131994 AND objid=hashtext($1::text)::oid AND granted`, object.String()).Scan(&killed)
}
func (f *reclaimFixture) fakeR2(handler http.HandlerFunc) {
	server := httptest.NewTLSServer(handler)
	f.t.Cleanup(server.Close)
	f.svc.Objects = assetstore.NewR2ThemeObjects(assetstore.R2{Endpoint: server.URL, HTTP: server.Client(), Bucket: "private", AccessKeyID: "fixture", SecretAccessKey: "fixture"})
}
func TestFeedLostCollectorSessionStopsBeforeNextDelete(t *testing.T) {
	f := newReclaimFixture(t)
	f.unlink()
	second := uuid.New()
	f.exec(`INSERT INTO product_feed_reclaims(object_id,file_hash,attempted_at) VALUES ($1, $2, now()+interval '1 second')`, second, f.digest)
	var deletes int
	f.fakeR2(func(w http.ResponseWriter, r *http.Request) {
		deletes++
		if deletes == 1 {
			if err := f.loseSession(f.object); err != nil {
				t.Error(err)
			}
			f.addLink("meta", uuid.New())
			f.exec(`UPDATE product_feed_links SET object_id=$1`, second)
		}
		w.WriteHeader(204)
	})
	if err := f.svc.reclaim(t.Context()); err == nil || deletes != 1 {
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
	second := uuid.New()
	f.exec(`INSERT INTO product_feed_reclaims(object_id,file_hash,attempted_at) VALUES ($1, $2, now()+interval '1 second')`, second, f.digest)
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
