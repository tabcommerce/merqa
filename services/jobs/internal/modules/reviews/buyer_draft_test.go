package reviews

import (
	"bytes"
	"context"
	"crypto/sha256"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestBuyerDraftWorkerChecksExpiryAtSettlement(t *testing.T) {
	for _, state := range []string{"ready", "canceled"} {
		t.Run(state, func(t *testing.T) {
			ctx, db := t.Context(), pgtest.Pool(t)
			store, upload := pgtest.Store(t, db), uuid.New()
			source := store
			var root int64
			if err := db.QueryRow(ctx, `INSERT INTO commerce.review_records(source_id,product_id,purchase_binding,rating,body,author,draft_expires_at) VALUES ($1, 1, 'purchase', 0, '', '', now()+interval '1 hour') RETURNING id`, source).Scan(&root); err != nil {
				t.Fatal(err)
			}
			var b bytes.Buffer
			if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
				t.Fatal(err)
			}
			cleanSize := b.Len()
			b.WriteString("trailing bytes")
			d := sha256.Sum256(b.Bytes())
			if _, err := db.Exec(ctx, `INSERT INTO merchant_media_usage(allocated_bytes) VALUES ($1)`, b.Len()+7); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, `INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,content_type,body_bytes,source_sha256,reserved_at,expires_at,state) VALUES ($1, $2, $3, $4, 'image/png', $5, $6, now(), now()+interval '4 minutes', 'queued')`, source, root, upload, uuid.New(), b.Len(), d[:]); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case "GET":
					_, _ = w.Write(b.Bytes())
				case "PUT":
					if state == "canceled" {
						// Expire after the durable PUT intent, before the worker can settle.
						c, cancel := context.WithTimeout(ctx, 2*time.Second)
						defer cancel()
						if _, err := db.Exec(c, `UPDATE commerce.review_records SET draft_expires_at=now()-interval '1 second' WHERE source_id=$1 AND id=$2`, source, root); err != nil {
							t.Error(err)
							w.WriteHeader(503)
							return
						}
					}
				default:
					t.Errorf("unexpected method %s", r.Method)
				}
			}))
			defer server.Close()
			w := MediaWorker{DB: db, Publisher: MediaPublisher{Private: assetstore.R2{Endpoint: server.URL, Bucket: "ugc", HTTP: server.Client(), AccessKeyID: "test", SecretAccessKey: "test"}}, Quota: func(context.Context, uuid.UUID) (int64, error) { return 1 << 20, nil }, TxLimit: paidTier}
			if ok, err := w.RunOne(ctx, store); err != nil || !ok {
				t.Fatalf("validate %t %v", ok, err)
			}
			want := 7
			if state == "ready" {
				want += cleanSize
			}
			var actual string
			var used int
			var digest []byte
			if err := db.QueryRow(ctx, `SELECT u.state,u.actual_sha256,m.allocated_bytes FROM commerce.review_media_uploads u JOIN merchant_media_usage m ON true WHERE u.id=$1`, upload).Scan(&actual, &digest, &used); err != nil || actual != state || len(digest) != 32 || used != want {
				t.Fatalf("state=%s usage=%d intent=%t err=%v", actual, used, len(digest) == 32, err)
			}
		})
	}
}

func TestExpiredBuyerDraftRefundsAndKeepsGCReceipts(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	store, source := pgtest.Store(t, db), uuid.New()
	var root int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.review_records(source_id,product_id,purchase_binding,rating,body,author,draft_expires_at) VALUES ($1, 1, 'purchase', 0, '', '', now()-interval '1 minute') RETURNING id`, source).Scan(&root); err != nil {
		t.Fatal(err)
	}
	d := sha256.Sum256([]byte("body"))
	for _, state := range []string{"validating", "ready"} {
		if _, err := db.Exec(ctx, `INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,content_type,body_bytes,source_sha256,reserved_at,expires_at,state,lease_token,lease_until,actual_bytes,actual_sha256) VALUES ($1, $2, $3, $4, 'image/png', 4, $5, now()-interval '10 minutes', now()-interval '5 minutes', $6, CASE WHEN $6='validating' THEN gen_random_uuid() END, CASE WHEN $6='validating' THEN now()+interval '1 minute' END, 3, $5)`, source, root, uuid.New(), uuid.New(), d[:], state); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, `INSERT INTO merchant_media_usage(allocated_bytes) VALUES (57)`); err != nil {
		t.Fatal(err)
	}
	deletes := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" {
			t.Error("unexpected object read/write")
		}
		deletes++
		w.WriteHeader(204)
	}))
	defer server.Close()
	w := MediaWorker{DB: db, Publisher: MediaPublisher{Private: assetstore.R2{Endpoint: server.URL, Bucket: "ugc", HTTP: server.Client(), AccessKeyID: "test", SecretAccessKey: "test"}}}
	if ok, err := w.ReapBuyerDraft(ctx, store); err != nil || !ok {
		t.Fatalf("reap: %v %v", ok, err)
	}
	if ok, err := w.ReapBuyerDraft(ctx, store); err != nil || ok {
		t.Fatal("terminal orphan still blocking next draft or repeatedly refunded", err)
	}
	var used int64
	var fenced int
	if err := db.QueryRow(ctx, `SELECT m.allocated_bytes,(SELECT count(*) FROM commerce.review_media_uploads u WHERE u.state='canceled' AND u.lease_token IS NULL AND u.actual_sha256 IS NOT NULL) FROM merchant_media_usage m`).Scan(&used, &fenced); err != nil || fenced != 2 || used != 50 {
		t.Fatalf("refund/fence: used=%d canceled=%d err=%v", used, fenced, err)
	}
	for range 2 {
		if ok, err := w.CleanupOne(ctx, store); err != nil || !ok {
			t.Fatal("delete orphan", err)
		}
	}
	if ok, err := w.ReapBuyerDraft(ctx, store); err != nil || !ok {
		t.Fatal("final prune", err)
	}
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.review_records WHERE id=$1`, root).Scan(&n); err != nil || n != 0 || deletes != 4 {
		t.Fatalf("prune roots=%d deletes=%d err=%v", n, deletes, err)
	}
}
