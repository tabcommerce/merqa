package feeds

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/jobs/internal/modules/storejobs"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
)

type reclaimFixture struct {
	t                   *testing.T
	db                  *pgxpool.Pool
	store, object, link uuid.UUID
	digest, path        string
	svc                 Service
}

func newReclaimFixture(t *testing.T) *reclaimFixture {
	db := pgtest.IsolatedPool(t)
	root := t.TempDir()
	f := &reclaimFixture{t: t, db: db, store: pgtest.Store(t, db), object: uuid.New(), link: uuid.New(), digest: fmt.Sprintf("%x", sha256.Sum256([]byte("rss"))), svc: Service{StagingDir: t.TempDir(), DB: db, Queries: sqlc.New(db), Objects: assetstore.NewDirectoryThemeObjects(root)}}
	f.path = filepath.Join(root, "feeds", f.object.String(), f.digest)
	if err := os.MkdirAll(filepath.Dir(f.path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.path, []byte("rss"), 0600); err != nil {
		t.Fatal(err)
	}
	f.addLink("google", f.link)
	return f
}
func (f *reclaimFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(context.Background(), query, args...); err != nil {
		f.t.Fatal(err)
	}
}
func (f *reclaimFixture) addLink(dest string, id uuid.UUID) {
	f.exec(`INSERT INTO product_feed_links(id,destination,market_id,language,token_hash,sealed_token,object_id,file_hash) VALUES ($1, $2, 'us', 'en', sha256($1::uuid::text::bytea), 'x', $3, $4)`, id, dest, f.object, f.digest)
}
func (f *reclaimFixture) unlink() {
	f.exec(`DELETE FROM product_feed_links WHERE id=$1`, f.link)
}
func (f *reclaimFixture) sweep() error {
	// A restarted Jobs instance sees no verified store connections in this schema.
	s := f.svc
	return s.Run(context.Background(), storejobs.New(storejobs.Deps{Queries: s.Queries, Logger: s.log()}))
}
func (f *reclaimFixture) removed() {
	f.t.Helper()
	if _, err := os.Stat(f.path); !errors.Is(err, os.ErrNotExist) {
		f.t.Fatalf("old unreferenced object survived the next sweep: %v", err)
	}
	var count int
	if err := f.db.QueryRow(context.Background(), `SELECT count(*) FROM product_feed_reclaims`).Scan(&count); err != nil || count != 0 {
		f.t.Fatal("remaining tickets", count, err)
	}
}
func TestFeedDeleteFailsThenRetries(t *testing.T) {
	f := newReclaimFixture(t)
	f.unlink()
	// Keep the object path occupied by a nonempty directory: DELETE must fail even as root.
	if err := os.Rename(f.path, f.path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.path, "occupied"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Objects.DeleteFeed(context.Background(), f.object, f.digest); err == nil {
		t.Fatal("expected storage failure")
	}
	first := f.sweep()
	if err := os.RemoveAll(f.path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.path+".saved", f.path); err != nil {
		t.Fatal(err)
	}
	f.unlink() // repeat the API deletion after its row has gone
	if err := f.sweep(); err != nil {
		t.Fatal(err)
	}
	f.removed()
	if first == nil {
		t.Fatal("worker failed to report the storage failure")
	}
}
func TestFeedSwapCrashReclaims(t *testing.T) {
	f := newReclaimFixture(t)
	raw, err := json.Marshal([]publication{{LinkID: f.link, ObjectID: f.object, FileHash: fmt.Sprintf("%x", sha256.Sum256([]byte("new"))), GeneratedAt: time.Now()}})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.svc.Queries.PublishFeedCopies(context.Background(), sqlc.PublishFeedCopiesParams{Copies: raw, SourceSite: "https://woo.example"}); err != nil {
		t.Fatal(err)
	}
	// Stop immediately after the actual publication statement, losing the visit's in-memory candidates.
	if err = f.sweep(); err != nil {
		t.Fatal(err)
	}
	f.removed()
}
func TestFeedSharedObjectKept(t *testing.T) {
	f := newReclaimFixture(t)
	f.addLink("meta", uuid.New())
	f.unlink()
	if err := f.sweep(); err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile(f.path); err != nil || string(body) != "rss" {
		t.Fatal("shared object lost", err)
	}
	f.exec(`DELETE FROM product_feed_links`)
	if err := f.sweep(); err != nil {
		t.Fatal(err)
	}
	f.removed()
}

func TestFeedCopySlots(t *testing.T) {
	f := newReclaimFixture(t)
	ctx := context.Background()
	// Two independent publishers can claim either free slot, even with the same store parity.
	hold := func(work func() error) error {
		return f.svc.withSession(ctx, func(q *sqlc.Queries) error { return withCopySlot(ctx, q, work) })
	}
	err := hold(func() error {
		return hold(func() error {
			err := hold(func() error { t.Fatal("third copy admitted"); return nil })
			var skipped *storejobs.Skipped
			if !errors.As(err, &skipped) {
				t.Fatalf("occupied slots: %v", err)
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := hold(func() error { return nil }); err != nil {
		t.Fatal("slot not released", err)
	}
}

func TestFeedStaleAcknowledgementKeepsFinalUnlink(t *testing.T) {
	f := newReclaimFixture(t)
	ctx := context.Background()
	f.addLink("meta", uuid.New())
	f.unlink()
	rows, err := f.svc.Queries.ListFeedReclaims(ctx, feedSlot(f.object))
	if err != nil || len(rows) != 1 {
		t.Fatal("missing shared reclaim candidate", rows, err)
	}
	f.exec(`DELETE FROM product_feed_links`)
	if err = f.svc.Queries.FinishFeedReclaims(ctx, sqlc.FinishFeedReclaimsParams{Finished: []uuid.UUID{rows[0].Ticket}}); err != nil {
		t.Fatal(err)
	}
	if err = f.sweep(); err != nil {
		t.Fatal(err)
	}
	f.removed()
}

func TestFeedSlotWaiterReleasesDatabaseConnection(t *testing.T) {
	f := newReclaimFixture(t)
	ctx := context.Background()
	cfg := f.db.Config()
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	other := Service{DB: pool}
	err = f.svc.withSession(ctx, func(q *sqlc.Queries) error {
		return withCopySlot(ctx, q, func() error {
			return f.svc.withSession(ctx, func(q *sqlc.Queries) error {
				return withCopySlot(ctx, q, func() error {
					err := other.withSession(ctx, func(q *sqlc.Queries) error {
						return withCopySlot(ctx, q, func() error { t.Fatal("third slot"); return nil })
					})
					var skipped *storejobs.Skipped
					if !errors.As(err, &skipped) {
						return fmt.Errorf("not deferred: %w", err)
					}
					check, stop := context.WithTimeout(ctx, 500*time.Millisecond)
					defer stop()
					return pool.Ping(check)
				})
			})
		})
	})
	if err != nil {
		t.Fatalf("waiting for the copy slot exhausted a replica's DB pool: %v", err)
	}
}

func TestFeedLinkDeletionRoles(t *testing.T) {
	for _, name := range []string{"api", "owner", "jobs", "storefront"} {
		t.Run(name, func(t *testing.T) {
			f := newReclaimFixture(t)
			ctx := context.Background()
			const roleDir = "../../../../../db/roles/"
			owner := roletest.SchemaOnly(t, f.db)
			if err := riverqueue.Migrate(ctx, owner, slog.New(slog.DiscardHandler)); err != nil {
				t.Fatal(err)
			}
			if err := eventbus.Initialize(ctx, owner, eventbus.Topic); err != nil {
				t.Fatal(err)
			}
			actor := owner
			if name != "owner" {
				actor = roletest.Committed(t, owner, roleDir+name+".sql", "merqa_s5_test_")
			}
			var previous uuid.UUID
			if name == "api" || name == "owner" {
				shared := uuid.New()
				f.addLink("meta", shared)
				if _, err := actor.Exec(ctx, `DELETE FROM product_feed_links WHERE id=$1`, shared); err != nil {
					t.Fatal(err)
				}
				if err := f.db.QueryRow(ctx, `SELECT ticket FROM product_feed_reclaims WHERE object_id=$1 AND file_hash=$2`, f.object, f.digest).Scan(&previous); err != nil {
					t.Fatal("direct link delete lost ticket", err)
				}
			}
			_, err := actor.Exec(ctx, `DELETE FROM product_feed_links`)
			if name != "api" && name != "owner" {
				var pe *pgconn.PgError
				if !errors.As(err, &pe) || pe.Code != "42501" {
					t.Fatalf("store DELETE should be denied: %v", err)
				}
				_, err = actor.Exec(ctx, `DELETE FROM product_feed_links`)
				if !errors.As(err, &pe) || pe.Code != "42501" {
					t.Fatalf("link DELETE should be denied: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var ticket uuid.UUID
			if err = f.db.QueryRow(ctx, `SELECT ticket FROM product_feed_reclaims WHERE object_id=$1 AND file_hash=$2`, f.object, f.digest).Scan(&ticket); err != nil || ticket == previous {
				t.Fatal("cascade lost new ticket", err)
			}
			jobs := roletest.Committed(t, owner, roleDir+"jobs.sql", "merqa_s5_gc_")
			f.svc.DB = jobs
			f.svc.Queries = sqlc.New(jobs)
			if page, err := f.svc.Inventory(ctx, "", 1); err != nil || (page.Scanned != 1 || page.Queued != 0) {
				t.Fatal("jobs role could not inventory", page, err)
			}
			if err = f.svc.reclaim(ctx); err != nil {
				t.Fatal(err)
			}
			f.removed()
		})
	}
}

func TestFeedLegacyInventoryReclaimsOnlyUnreferenced(t *testing.T) {
	f := newReclaimFixture(t)
	ctx := context.Background()
	orphan := fmt.Sprintf("%x", sha256.Sum256([]byte("old")))
	orphanPath := filepath.Join(filepath.Dir(f.path), orphan)
	if err := os.WriteFile(orphanPath, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	for round := range 2 {
		var queued int64
		after := ""
		for {
			page, err := f.svc.Inventory(ctx, after, 1)
			if err != nil {
				t.Fatal(err)
			}
			queued += page.Queued
			if page.Done {
				break
			}
			after = page.Next
		}
		if queued != int64(1-round) {
			t.Fatal("inventory tickets", round, queued)
		}
	}
	if _, err := os.Stat(orphanPath); err != nil {
		t.Fatal("inventory deleted an object", err)
	}
	if err := f.sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphanPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("legacy orphan retained", err)
	}
	if _, err := os.Stat(f.path); err != nil {
		t.Fatal("linked object lost", err)
	}
	// A formerly unknown version becomes referenced after listing and before GC.
	f.exec(`INSERT INTO product_feed_reclaims(object_id,file_hash) VALUES ($1, $2)`, f.object, f.digest)
	if err := f.sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.path); err != nil {
		t.Fatal("global reference overlooked", err)
	}
}
