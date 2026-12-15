package bootstrap

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/jobs/internal/svc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
)

func TestScheduledReviewMediaValidation(t *testing.T) {
	ctx, db := t.Context(), pgtest.FreshDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	store := pgtest.Store(t, db)
	source := store
	exec(`INSERT INTO commerce.review_records(source_id,id,product_id,body,author,rating) VALUES ($1, 12, 1, 'body', 'buyer', 5)`, source)
	key, _ := sealedbox.GenerateKey()
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewGray(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	clean := imageData.Len()
	imageData.WriteString("private source trailer")
	digest := sha256.Sum256(imageData.Bytes())
	first, second, held := uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,content_type,body_bytes,source_sha256,reserved_at,expires_at,state,lease_token,lease_until,retry_at) SELECT $1, 12, id, gen_random_uuid(), 'image/png', $5, $6, now(), now()+interval '4 minutes', state, CASE WHEN state='validating' THEN gen_random_uuid() END, expiry, now()+retry FROM (VALUES($2::uuid,'validating',now()-interval '1 minute',interval '-2 hours'),($3::uuid,'queued',NULL,interval '-1 hour'),($4::uuid,'validating',now()+interval '1 hour',interval '-3 hours')) u(id,state,expiry,retry)`, source, first, second, held, imageData.Len(), digest[:])
	exec(`INSERT INTO merchant_media_usage(allocated_bytes) VALUES ($1)`, 3*imageData.Len()+19)
	var puts int
	objects := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, fmt.Sprintf("/ugc/stores/%s/reviews/12/", store)) || r.Header.Get("Authorization") == "" {
			t.Errorf("unexpected object %s", r.URL.Path)
		}
		switch r.Method {
		case "GET":
			_, _ = w.Write(imageData.Bytes())
		case "PUT":
			puts++
			b, _ := io.ReadAll(r.Body)
			if len(b) != clean {
				t.Error("stored unsanitized PNG")
			}
			if strings.Contains(r.URL.Path, second.String()) {
				_, err := db.Exec(ctx, `UPDATE stores SET suspended_at=now()`)
				if err != nil {
					t.Error(err)
				}
			}
		default:
			t.Error(r.Method)
		}
	}))
	defer objects.Close()
	logger := slog.New(slog.DiscardHandler)
	if err := riverqueue.Migrate(ctx, db, logger); err != nil {
		t.Fatal(err)
	}
	if err := eventbus.Initialize(ctx, db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	workerDB := roletest.Committed(t, db, "../../../../db/roles/jobs.sql", "media_validator_")
	sc := &svc.ServiceContext{DB: workerDB, Now: time.Now, SealingKey: key, Logger: logger, HTTP: &http.Client{Transport: fxHTTPTransport(func(r *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("unexpected provider or Woo call: %s", r.URL.Host)
	})}}
	sc.Config.ReviewObjects = assetstore.R2{Endpoint: objects.URL, Bucket: "ugc", AccessKeyID: "fixture", SecretAccessKey: "fixture", HTTP: objects.Client()}
	_, jobs, _ := NewJobs(sc)
	for _, job := range jobs {
		if job.Name != "review_media_validate" {
			continue
		}
		for range 4 {
			job.Run(ctx)
		}
		var a, b, c string
		var used int
		if err := db.QueryRow(ctx, `SELECT max(state) FILTER(WHERE id=$1),max(state) FILTER(WHERE id=$2),max(state) FILTER(WHERE id=$3),max(allocated_bytes) FROM commerce.review_media_uploads JOIN merchant_media_usage ON true`, first, second, held).Scan(&a, &b, &c, &used); err != nil || a != "ready" || b != "canceled" || c != "validating" || used != 19+clean+imageData.Len() || puts != 2 {
			t.Fatalf("states %s/%s/%s, used %d, puts %d: %v", a, b, c, used, puts, err)
		}
		exec(`UPDATE stores SET suspended_at=NULL`)
		exec(`UPDATE commerce.review_media_uploads SET lease_until=now() WHERE id=$1`, held)
		for range 2 {
			job.Run(ctx)
		}
		if err := db.QueryRow(ctx, `SELECT state,allocated_bytes FROM commerce.review_media_uploads JOIN merchant_media_usage ON true WHERE id=$1`, held).Scan(&c, &used); err != nil || c != "ready" || used != 19+2*clean || puts != 3 {
			t.Fatalf("lease expired: state %s used %d puts %d: %v", c, used, puts, err)
		}
		return
	}
	t.Fatal("no scheduled review media validator")
}
