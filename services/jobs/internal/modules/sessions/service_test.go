package sessions

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

var now = time.Date(2026, 10, 25, 12, 7, 0, 0, time.UTC)

// buffer adds an open row the way Storefront's flush does.
func buffer(t *testing.T, db *pgxpool.Pool, store uuid.UUID, bucket time.Time, landing string, sessions int) {
	t.Helper()
	_, err := db.Exec(context.Background(), `INSERT INTO session_buffer(bucket_start,channel,source,landing,device,country,sessions,cart_sessions) VALUES ($1, 'direct', '', $2, 'mobile', 'US', $3, 1)`, bucket, landing, sessions)
	if err != nil {
		t.Fatal(err)
	}
}

func count(t *testing.T, db *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestClaimTakesClosedBucketsOnce(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	closed := time.Date(2026, 10, 25, 11, 45, 0, 0, time.UTC) // ended at 12:00, long settled
	buffer(t, db, store, closed, "/a", 2)
	buffer(t, db, store, closed, "/b", 1)
	buffer(t, db, store, time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC), "/open", 5) // still open at 12:07

	s := &Service{DB: db, Now: func() time.Time { return now }}
	var wg sync.WaitGroup
	batches := make([]int64, 4)
	for i := range batches {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			n, _, err := s.claim(ctx, store, true)
			if err != nil {
				t.Error(err)
			}
			batches[i] = n
		}(i)
	}
	wg.Wait()
	total := int64(0)
	for _, n := range batches {
		total += n
	}
	if total != 2 {
		t.Fatalf("claimed %d rows across concurrent runs, want the 2 closed rows once: %v", total, batches)
	}
	if n := count(t, db, `SELECT count(*) FROM session_buffer WHERE deliver_to_pg`); n != 2 {
		t.Fatalf("PG-marked rows %d, want both settled rows", n)
	}
	if n := count(t, db, `SELECT count(*) FROM session_buffer WHERE batch_id IS NULL`); n != 1 {
		t.Fatalf("open rows left %d, want the still-open bucket", n)
	}
}

func TestExpiredCountsAreDroppedAndRecorded(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	old := now.Add(-31 * 24 * time.Hour).Truncate(15 * time.Minute)
	buffer(t, db, store, old, "/a", 2)
	buffer(t, db, store, old.Add(15*time.Minute), "/a", 3)
	buffer(t, db, store, now.Add(-time.Hour).Truncate(15*time.Minute), "/fresh", 1)
	// A claimed batch past retention is dropped too.
	if _, err := db.Exec(ctx, `UPDATE session_buffer SET batch_id=gen_random_uuid(),claimed_at=$1 WHERE bucket_start=$2`, now, old); err != nil {
		t.Fatal(err)
	}
	s := &Service{DB: db, Now: func() time.Time { return now }}
	for range 2 { // idempotent across ticks
		if err := s.Expire(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := count(t, db, `SELECT count(*) FROM session_buffer`); n != 1 {
		t.Fatalf("rows left %d, want only the fresh one", n)
	}
	if n := count(t, db, `SELECT sessions FROM session_drops WHERE day=$1`, old.Format("2006-01-02")); n != 5 {
		t.Fatalf("recorded drops %d, want 5", n)
	}
}

func TestExitedStoreBufferIsRemoved(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	buffer(t, db, store, now.Add(-time.Hour).Truncate(15*time.Minute), "/", 1)
	if _, err := db.Exec(ctx, `INSERT INTO session_drops(day,sessions) VALUES ('2026-09-01', 4)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO store_exit(phase) VALUES ('pending')`); err != nil {
		t.Fatal(err)
	}
	if err := completeExit(ctx, db, store); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, `SELECT (SELECT count(*) FROM session_buffer)+(SELECT count(*) FROM session_drops)`); n != 0 {
		t.Fatalf("exited store still has %d session rows", n)
	}
}

// completeExit is the store exit's final step (storeexit.Service).
func completeExit(ctx context.Context, db *pgxpool.Pool, store uuid.UUID) error {
	return sqlc.New(db).CompleteStoreExit(ctx)
}
