package bootstrap

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/jobs/internal/svc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestSessionDeliveryChoosesOneSinkPerStore(t *testing.T) {
	ctx, db := t.Context(), pgtest.FreshDB(t)
	pgtest.Store(t, db)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}

	var localSent, legacySent atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/pilot/" {
			localSent.Add(1)
		} else if r.URL.Path == "/legacy/" {
			legacySent.Add(1)
		} else {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"applied":true}`)
	}))
	defer remote.Close()
	if _, err := db.Exec(ctx, `INSERT INTO session_buffer(bucket_start,channel,source,landing,device,country,sessions,cart_sessions,checkout_sessions) VALUES (date_bin('15 minutes',now()-interval '1 hour',timestamptz '2000-01-01Z'), 'email', 'private', '/private', 'desktop', 'GB', $1, 3, 1)`, 7); err != nil {
		t.Fatal(err)
	}
	sc := &svc.ServiceContext{DB: db, Now: time.Now, HTTP: remote.Client(), SealingKey: key, Logger: slog.New(slog.DiscardHandler), Config: svc.Config{}}
	_, jobs, _ := NewJobs(sc)
	if _, err := db.Exec(ctx, `ALTER TABLE commerce.analytics_session_buckets ADD CONSTRAINT reject_first_move CHECK (sessions <> 7)`); err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.Name != "session_delivery" {
			continue
		}
		for range 3 {
			job.Run(ctx)
		}
		var frozen uuid.UUID
		var counted, failures int
		var acknowledged bool
		if err := db.QueryRow(ctx, `SELECT b.batch_id,
		 (SELECT count(*) FROM commerce.analytics_session_buckets), s.consecutive_failures, s.activity_at IS NOT NULL
		 FROM session_buffer b JOIN store_job_status s ON true
		 WHERE b.sessions=7 AND s.job='session_delivery'`).Scan(&frozen, &counted, &failures, &acknowledged); err != nil {
			t.Fatal(err)
		}
		if frozen == uuid.Nil || counted != 0 || failures != 3 || acknowledged || localSent.Load() != 0 {
			t.Fatalf("failed PG move: batch=%s counted=%d failures=%d acknowledged=%t Woo=%d", frozen, counted, failures, acknowledged, localSent.Load())
		}
		if _, err := db.Exec(ctx, `ALTER TABLE commerce.analytics_session_buckets DROP CONSTRAINT reject_first_move`); err != nil {
			t.Fatal(err)
		}
		// Retry obeys the original PG choice even if an unrelated credential
		// can no longer be decrypted. Keep verification evidence unchanged.

		job.Run(ctx)
		var waiting uuid.UUID
		if err := db.QueryRow(ctx, `SELECT batch_id FROM session_buffer`).Scan(&waiting); err != nil || waiting != frozen {
			t.Fatalf("backoff did not retain batch %s: batch=%s err=%v", frozen, waiting, err)
		}
		if _, err := db.Exec(ctx, `UPDATE store_job_status SET last_run_at=now()-interval '2 minutes' WHERE job='session_delivery'`); err != nil {
			t.Fatal(err)
		}
		job.Run(ctx)
		job.Run(ctx)
		break
	}
	var n, c, k, remaining int
	if err := db.QueryRow(ctx, `SELECT coalesce(sum(sessions),0),coalesce(sum(cart_sessions),0),coalesce(sum(checkout_sessions),0),
	 (SELECT count(*) FROM session_buffer) FROM commerce.analytics_session_buckets WHERE channel='email' AND source='private' AND landing='/private' AND device='desktop' AND country='GB' AND converted_sessions=0`).Scan(&n, &c, &k, &remaining); err != nil {
		t.Fatal(err)
	}
	if n != 7 || c != 3 || k != 1 || remaining != 0 || localSent.Load() != 0 || legacySent.Load() != 0 {
		t.Fatalf("PG counts=%d/%d/%d, buffer=%d; external calls pilot=%d legacy=%d", n, c, k, remaining, localSent.Load(), legacySent.Load())
	}
}

func TestSessionDeliveryEnrollmentDoesNotReplayFrozenWooBatch(t *testing.T) {
	ctx, db := t.Context(), pgtest.FreshDB(t)
	pgtest.Store(t, db)
	now := time.Now().UTC().Truncate(15 * time.Minute)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}

	var applied atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Woo committed, but the caller sees only the gateway error.
		applied.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer remote.Close()
	if _, err := db.Exec(ctx, `INSERT INTO session_buffer(bucket_start,channel,source,landing,device,country,sessions,cart_sessions,checkout_sessions) VALUES ($1, 'email', '', '/', 'desktop', '', 7, 3, 1)`, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	sc := &svc.ServiceContext{DB: db, Now: func() time.Time { return now }, HTTP: remote.Client(), SealingKey: key, Logger: slog.New(slog.DiscardHandler)}
	// Reproduce a persisted claim whose Woo response was lost before cutover.
	frozen := uuid.New()
	if _, err := db.Exec(ctx, `UPDATE session_buffer SET batch_id=$1,claimed_at=$2,deliver_to_pg=false`, frozen, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO session_buffer(bucket_start,channel,source,landing,device,country,sessions,cart_sessions,checkout_sessions) VALUES ($1, 'email', '', '/', 'desktop', '', 13, 3, 1)`, now.Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}

	sessionDeliverySweep(t, sc)(ctx)
	var kept, open, facts, failures int
	var activity pgtype.Timestamptz
	if err := db.QueryRow(ctx, `SELECT
	 (SELECT count(*) FROM session_buffer WHERE batch_id=$1 AND sessions=7),
	 (SELECT count(*) FROM session_buffer WHERE batch_id IS NULL AND sessions=13),
	 (SELECT count(*) FROM commerce.analytics_session_buckets), consecutive_failures, activity_at
	 FROM store_job_status WHERE job='session_delivery'`, frozen).Scan(&kept, &open, &facts, &failures, &activity); err != nil {
		t.Fatal(err)
	}
	if kept != 1 || open != 1 || facts != 0 || failures != 1 || activity.Valid || applied.Load() != 0 {
		t.Fatalf("enrollment: retained=%d open=%d PG buckets=%d failures=%d activity=%v Woo writes=%d", kept, open, facts, failures, activity, applied.Load())
	}
}

func TestSessionDeliveryAdvancesPGActivityToNewestBucketEnd(t *testing.T) {
	ctx, db := t.Context(), pgtest.FreshDB(t)
	pgtest.Store(t, db)
	now := time.Now().UTC().Truncate(15 * time.Minute)
	prior, older, newest := now.Add(-45*time.Minute), now.Add(-time.Hour), now.Add(-30*time.Minute)
	if _, err := db.Exec(ctx, `INSERT INTO store_job_status(job,last_run_at,activity_at) VALUES ('session_delivery', now(), $1)`, prior); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO session_buffer(bucket_start,channel,source,landing,device,country,sessions,cart_sessions,checkout_sessions) SELECT x, 'email', '', '/', 'desktop', '', 7, 3, 1 FROM unnest($1::timestamptz[]) x`, []time.Time{older, newest}); err != nil {
		t.Fatal(err)
	}
	sc := &svc.ServiceContext{DB: db, Now: func() time.Time { return now }, Logger: slog.New(slog.DiscardHandler), Config: svc.Config{}}
	run := sessionDeliverySweep(t, sc)
	check := func(wantBuckets int, wantActivity time.Time) {
		t.Helper()
		var buckets, failures int
		var activity time.Time
		if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM commerce.analytics_session_buckets), consecutive_failures, activity_at
		 FROM store_job_status WHERE job='session_delivery'`).Scan(&buckets, &failures, &activity); err != nil {
			t.Fatal(err)
		}
		if buckets != wantBuckets || failures != 0 || !activity.Equal(wantActivity) {
			t.Fatalf("PG buckets=%d failures=%d activity=%s, want %d/0/%s", buckets, failures, activity, wantBuckets, wantActivity)
		}
	}
	run(ctx)
	check(2, newest.Add(15*time.Minute))
	// A late flush may write an older settled bucket; an empty sweep follows it.
	if _, err := db.Exec(ctx, `INSERT INTO session_buffer(bucket_start,channel,source,landing,device,country,sessions,cart_sessions,checkout_sessions) VALUES ($1, 'email', '', '/', 'desktop', '', 5, 0, 0)`, older.Add(-15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	run(ctx)
	check(3, newest.Add(15*time.Minute))
	run(ctx)
	check(3, newest.Add(15*time.Minute))
}

func sessionDeliverySweep(t *testing.T, sc *svc.ServiceContext) func(context.Context) {
	t.Helper()
	_, jobs, _ := NewJobs(sc)
	for _, job := range jobs {
		if job.Name == "session_delivery" {
			return job.Run
		}
	}
	t.Fatal("session_delivery sweep not registered")
	return nil
}

func TestNoScheduledTrafficReports(t *testing.T) {
	// Even leftover deployment variables must not register background GA4 work.
	t.Setenv("APP_ENV", "development")
	t.Setenv("POSTGRES_DSN", "postgres://localhost/projectw_test")
	t.Setenv("SEALING_KEY", "fixture")
	t.Setenv("GA4_OAUTH_CLIENT_ID", "legacy-ga4")
	t.Setenv("GA4_OAUTH_CLIENT_SECRET", "legacy-secret")
	cfg, err := svc.NewConfig()
	if err != nil {
		t.Fatal(err)
	}
	_, jobs, _ := NewJobs(&svc.ServiceContext{Config: cfg, Now: time.Now, HTTP: &http.Client{}})
	for _, job := range jobs {
		if job.Name == "ga4_reports" {
			t.Fatal("viewer-independent GA4 work still registered")
		}
	}
}
