package feeds

import (
	"context"
	"github.com/jackc/pgx/v5/pgtype"
	"log/slog"
	"tabcommerce.io/jobs/internal/modules/storejobs"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func TestDueFeedStoreUsesLocalIdentity(t *testing.T) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	q := sqlc.New(db)

	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO product_feed_links(destination,market_id,language,token_hash,sealed_token) VALUES ('google','ca','fr_CA',sha256(uuid_send(gen_random_uuid())),'x')`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	rows, err := q.ListDueFeedConnections(ctx, sqlc.ListDueFeedConnectionsParams{Job: Job, AsOf: pgtype.Timestamptz{Time: now, Valid: true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0] != store {
		t.Fatalf("unexpected due store: %v", rows)
	}
}

// Two sources own the two real PG copy locks for a simulated ten-minute visit.
// Other rounds re-read eligibility from PG, as a replacement Jobs instance would.
func TestFeedFailureCadence(t *testing.T) {
	ctx := t.Context()
	db := pgtest.IsolatedPool(t)
	q := sqlc.New(db)
	{
		pgtest.Store(t, db)
		if _, err := db.Exec(ctx, `INSERT INTO product_feed_links(destination,market_id,language,token_hash,sealed_token) VALUES ('google', 'ca', 'fr_CA', sha256(uuid_send(gen_random_uuid())), 'x')`); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	due := func() []uuid.UUID {
		t.Helper()
		d, err := q.ListDueFeedConnections(ctx, sqlc.ListDueFeedConnectionsParams{Job: Job, AsOf: pgtype.Timestamptz{Time: now, Valid: true}})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	for _, delay := range []time.Duration{2, 4, 8, 15, 15, 0} {
		rows := due()
		if len(rows) != 1 {
			t.Fatalf("at %v, %d due before visit", now, len(rows))
		}
		s := storejobs.New(storejobs.Deps{Queries: q, Logger: slog.Default(), Concurrency: 2, Now: func() time.Time { return now }})
		held := make(chan struct{}, 2)
		returned := make(chan struct{}, 2)
		release := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.SweepLocalStores(ctx, Job, StoreTimeout, rows, func(ctx context.Context, _ uuid.UUID) error {
				defer func() { returned <- struct{}{} }()
				return (&Service{DB: db}).withSession(ctx, func(q *sqlc.Queries) error {
					return withCopySlot(ctx, q, func() error {
						held <- struct{}{}
						<-release
						if delay > 0 {
							return context.DeadlineExceeded
						}
						return nil
					})
				})
			})
		}()
		for range 1 {
			select {
			case <-held:
			case <-returned:
				// Another process may already hold one database-wide slot. Let the
				// other visit finish before reporting the fixture contention.
				close(release)
				<-done
				t.Fatal("visit returned before both copy slots were acquired")
			case <-done:
				t.Fatal("both visits must acquire a copy slot")
			}
		}
		if delay > 0 {
			now = now.Add(StoreTimeout)
		}
		close(release)
		<-done
		if delay == 0 {
			now = now.Add(time.Minute)
			if len(due()) != 1 {
				t.Fatal("success did not restore next tick")
			}
			break
		}
		now = now.Add(delay*time.Minute - time.Microsecond)
		if len(due()) != 0 {
			t.Fatalf("sources eligible before %dm cooldown", delay/time.Duration(1))
		}
		now = now.Add(time.Microsecond)
		if delay == 2 {
			// Expired merchant backoff plus platform contention: retry next tick with
			// the failure streak intact. The next source failure must still wait 4m.
			s.SweepLocalStores(ctx, Job, StoreTimeout, due(), func(context.Context, uuid.UUID) error {
				return &storejobs.Skipped{Reason: "feed copy slots busy"}
			})
			now = now.Add(time.Minute)
			if len(due()) != 1 {
				t.Fatal("platform contention restarted merchant backoff")
			}
		}
	}
}
