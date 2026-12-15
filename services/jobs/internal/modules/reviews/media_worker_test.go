package reviews

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func paidTier(context.Context, pgx.Tx, uuid.UUID) (int64, error) { return 1 << 20, nil }

func TestMediaWorkerFencesLeaseAndSettlesOnce(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	source := store
	id := uuid.New()
	var rid int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.review_records(source_id,product_id,body,rating,author,status,version) VALUES ($1, 1, 'review', 5, 'shopper', 'approved', 9) RETURNING id`, source).Scan(&rid); err != nil {
		t.Fatal(err)
	}
	var input bytes.Buffer
	if err := png.Encode(&input, image.NewGray(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	actual := input.Len()
	input.WriteString("private")
	sum := sha256.Sum256(input.Bytes())
	if _, err := db.Exec(ctx, `INSERT INTO merchant_media_usage(allocated_bytes) VALUES ($1)`, input.Len()+42); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,content_type,body_bytes,source_sha256,reserved_at,expires_at,state) VALUES ($1, $2, $3, $4, 'image/png', $5, $6, now(), now()+interval '5 minutes', 'queued')`, source, rid, id, uuid.New(), input.Len(), sum[:]); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	var puts atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			_, _ = w.Write(input.Bytes())
		case "PUT":
			if puts.Add(1) == 1 {
				close(started)
				select {
				case <-release:
				case <-r.Context().Done():
				}
			}
		default:
			t.Errorf("unexpected method: %s", r.Method)
		}
	}))
	defer server.Close()
	w := MediaWorker{DB: db, Publisher: MediaPublisher{Private: assetstore.R2{Endpoint: server.URL, Bucket: "private", AccessKeyID: "test", SecretAccessKey: "test", HTTP: server.Client()}}, Quota: func(context.Context, uuid.UUID) (int64, error) { return 1 << 20, nil }, TxLimit: paidTier}
	result := make(chan error, 1)
	go func() { _, err := w.RunOne(ctx, store); result <- err }()
	select {
	case err := <-result:
		t.Fatalf("never reached PUT: %v", err)
	case <-started:
	}
	// A second session can expire the claim while R2 is blocked: no DB lock
	// spans the transfer. The next claim wins and consumes the reservation once.
	if _, err := db.Exec(ctx, `UPDATE commerce.review_media_uploads SET lease_until=now()-interval '1 second' WHERE id=$1`, id); err != nil {
		close(release)
		t.Fatal(err)
	}
	ok, err := w.RunOne(ctx, store)
	close(release)
	if err != nil || !ok {
		t.Fatalf("replacement claim: %t %v", ok, err)
	}
	if err := <-result; !errors.Is(err, ErrMediaLease) {
		t.Fatalf("old lease: %v", err)
	}
	var state string
	var version, usage, size, mediaID int64
	var digest []byte
	if err := db.QueryRow(ctx, `SELECT u.state,u.approved_version,u.actual_bytes,u.actual_sha256,u.media_id,m.allocated_bytes FROM commerce.review_media_uploads u JOIN merchant_media_usage m ON true WHERE u.id=$1`, id).Scan(&state, &version, &size, &digest, &mediaID, &usage); err != nil {
		t.Fatal(err)
	}
	if state != "ready" || version != 0 || mediaID < 1 || size != int64(actual) || len(digest) != 32 || usage != 42+size {
		t.Fatalf("settlement: %s approval=%d size=%d usage=%d", state, version, size, usage)
	}
	var parentVersion int64
	var status string
	if err := db.QueryRow(ctx, `SELECT version,status FROM commerce.review_records WHERE source_id=$1 AND id=$2`, source, rid).Scan(&parentVersion, &status); err != nil {
		t.Fatal(err)
	}
	if status != "approved" || parentVersion != 10 {
		t.Fatalf("previous approval must survive but stale moderation version must not: %s v%d", status, parentVersion)
	}
	if ok, err := w.RunOne(ctx, store); ok || err != nil {
		t.Fatalf("replayed ready: %t %v", ok, err)
	}
}

func TestMediaWorkerRefundAndCleanup(t *testing.T) {
	for _, mode := range []string{"expired", "revoked", "invalid", "quota", "ambiguous"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			db := pgtest.Pool(t)
			store := pgtest.Store(t, db)
			source, id := store, uuid.New()
			var review int64
			if err := db.QueryRow(ctx, `INSERT INTO commerce.review_records(source_id,product_id,rating,body,author) VALUES ($1, 1, 3, 'text', 'shopper') RETURNING id`, source).Scan(&review); err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(buf.Bytes())
			if mode == "invalid" {
				sum[0] ^= 1
			}
			state := "queued"
			if mode == "expired" {
				state = "reserved"
			}
			if _, err := db.Exec(ctx, `INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,content_type,body_bytes,source_sha256,reserved_at,expires_at,state,attempts) VALUES ($1, $2, $3, $4, 'image/png', $5, $6, now()-interval '10 minutes', now()-interval '5 minutes', $7, 4)`, source, review, id, uuid.New(), buf.Len(), sum[:], state); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, `INSERT INTO merchant_media_usage(allocated_bytes) VALUES ($1)`, buf.Len()+8); err != nil {
				t.Fatal(err)
			}
			if mode == "revoked" {
				if _, err := db.Exec(ctx, `UPDATE commerce.review_records SET status='trash' WHERE id=$1`, review); err != nil {
					t.Fatal(err)
				}
			}
			var puts, deletes atomic.Int32
			var putPath string
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case "GET":
					if mode == "expired" || mode == "revoked" {
						t.Error("revoked input opened")
					}
					_, _ = w.Write(buf.Bytes())
				case "PUT":
					puts.Add(1)
					putPath = r.URL.Path
					if mode == "ambiguous" {
						w.WriteHeader(503)
					}
				case "DELETE":
					if !strings.HasSuffix(r.URL.Path, "/stage/"+id.String()) && (putPath == "" || r.URL.Path != putPath) {
						t.Error("deleted another object")
					}
					if deletes.Add(1) == 1 {
						w.WriteHeader(503)
					}
				default:
					t.Errorf("unexpected %s", r.Method)
				}
			}))
			defer server.Close()
			w := MediaWorker{DB: db, Publisher: MediaPublisher{Private: assetstore.R2{Endpoint: server.URL, Bucket: "private", AccessKeyID: "key", SecretAccessKey: "secret", HTTP: server.Client()}}, Quota: func(context.Context, uuid.UUID) (int64, error) { return 1, nil }, TxLimit: paidTier}
			var ok bool
			var err error
			if mode == "expired" {
				ok, err = w.ReapOne(ctx, store)
			} else {
				ok, err = w.RunOne(ctx, store)
			}
			if !ok || (err != nil) != (mode == "ambiguous") {
				t.Fatalf("process: %v %v", ok, err)
			}
			var actualState string
			var used int64
			if err = db.QueryRow(ctx, `SELECT state,allocated_bytes FROM commerce.review_media_uploads JOIN merchant_media_usage ON true WHERE id=$1`, id).Scan(&actualState, &used); err != nil {
				t.Fatal(err)
			}
			want := "canceled"
			if mode == "invalid" {
				want = "rejected"
			}
			if mode == "expired" {
				want = "expired"
			}
			if actualState != want || used != 8 {
				t.Fatalf("%s, usage %d", actualState, used)
			}
			if puts.Load() > 0 {
				if ok, err := w.CleanupOne(ctx, store); err != nil || ok {
					t.Fatal("cleaned during possible in-flight PUT")
				}
			}
			for attempt := 0; attempt < 2; attempt++ {
				if _, err = db.Exec(ctx, `UPDATE commerce.review_media_uploads SET gc_after=now() WHERE id=$1`, id); err != nil {
					t.Fatal(err)
				}
				ok, err = w.CleanupOne(ctx, store)
				if !ok || (err != nil) != (attempt == 0) {
					t.Fatalf("cleanup #%d: %v %v", attempt, ok, err)
				}
			}
			if ok, err := w.CleanupOne(ctx, store); err != nil || ok {
				t.Fatal("cleaned again after ack")
			}
			expected := int32(2)
			if mode == "quota" || mode == "ambiguous" {
				expected = 3
			}
			if deletes.Load() != expected {
				t.Fatalf("%d deletes, want %d", deletes.Load(), expected)
			}
		})
	}
}
