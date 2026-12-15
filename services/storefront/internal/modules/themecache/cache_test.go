package themecache

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
)

// seedTheme gives store a live theme with one template and returns its id.
func seedTheme(t *testing.T, pool *pgxpool.Pool, store uuid.UUID, body string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	var id uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO themes (name, role) VALUES ('Test', 'main') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	setFile(t, pool, store, id, body)
	snapshotTheme(t, pool, store, id)
	return id
}

// setFile stores templates/index.json for the theme with body.
func setFile(t *testing.T, pool *pgxpool.Pool, store, theme uuid.UUID, body string) {
	t.Helper()
	ctx := context.Background()
	sum := sha256.Sum256([]byte(body))
	if _, err := pool.Exec(ctx, `INSERT INTO theme_blobs (sha256, body) VALUES ($1, $2) ON CONFLICT DO NOTHING`, sum[:], []byte(body)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM theme_blobs WHERE sha256 = $1`, sum[:]) })
	if _, err := pool.Exec(ctx, `INSERT INTO theme_files (theme_id, path, sha256, size) VALUES ($1, 'templates/index.json', $2, $3)
		ON CONFLICT (theme_id, path) DO UPDATE SET sha256 = EXCLUDED.sha256, size = EXCLUDED.size`, theme, sum[:], len(body)); err != nil {
		t.Fatal(err)
	}
}

func newCache(pool *pgxpool.Pool) *Cache {
	return New(Deps{DB: pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), AssetsBaseURL: "https://assets.test"})
}

func TestLoadRefusesThemeOfAnotherStore(t *testing.T) {
	pool := pgtest.Pool(t)
	ctx := context.Background()
	other := pgtest.IsolatedPool(t)
	storeA, storeB := pgtest.Store(t, pool), pgtest.Store(t, other)
	secret := `{"store":"A-` + uuid.NewString() + `"}`
	themeA := seedTheme(t, pool, storeA, secret)
	cache := newCache(pool)

	// Before and after A's theme is cached, B never receives A's files.
	for _, step := range []string{"cold", "after A loaded"} {
		got, err := newCache(other).Load(ctx, storeB, themeA, 1)
		if err == nil {
			if body, _ := got.GetThemeFile(ctx, "templates/index.json"); body != nil {
				t.Fatalf("%s: store B read store A's template %q", step, body)
			}
		}
		live, err := cache.Load(ctx, storeA, themeA, 1)
		if err != nil {
			t.Fatal(err)
		}
		if body, _ := live.GetThemeFile(ctx, "templates/index.json"); string(body) != secret {
			t.Fatalf("%s: store A's own template = %q", step, body)
		}
	}
}

func TestRefreshServesNewLiveVersion(t *testing.T) {
	pool := pgtest.Pool(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	themeID := seedTheme(t, pool, store, `{"v":"one-`+uuid.NewString()+`"}`)
	cache := newCache(pool)

	first, err := cache.Live(ctx, store)
	if err != nil || first.Version != 1 {
		t.Fatalf("Live = %+v, %v", first, err)
	}
	next := `{"v":"two-` + uuid.NewString() + `"}`
	setFile(t, pool, store, themeID, next)
	if _, err := pool.Exec(ctx, `UPDATE themes SET version = version + 1 WHERE id = $1`, themeID); err != nil {
		t.Fatal(err)
	}
	snapshotTheme(t, pool, store, themeID)
	if err := cache.Refresh(ctx, store); err != nil {
		t.Fatal(err)
	}
	second, err := cache.Live(ctx, store)
	if err != nil || second.Version != 2 {
		t.Fatalf("Live after Refresh = %+v, %v", second, err)
	}
	if body, _ := second.GetThemeFile(ctx, "templates/index.json"); string(body) != next {
		t.Fatalf("Live after Refresh serves %q, want the saved version", body)
	}
}

func snapshotTheme(t *testing.T, pool *pgxpool.Pool, store, theme uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	tx, e := pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(ctx)
	var revision uuid.UUID
	e = tx.QueryRow(ctx, `INSERT INTO theme_revisions(theme_id,theme_version,source,digest)
 SELECT id,version,'baseline',sha256('test'::bytea) FROM themes WHERE id=$1 RETURNING id`, theme).Scan(&revision)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = tx.Exec(ctx, `INSERT INTO theme_revision_files(revision_id,path,sha256,size) SELECT $2,path,sha256,size FROM theme_files WHERE theme_id=$1`, theme, revision); e != nil {
		t.Fatal(e)
	}
	if e = tx.Commit(ctx); e != nil {
		t.Fatal(e)
	}
}
func TestThemePreviewRevisionIsolation(t *testing.T) {
	pool := pgtest.Pool(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	old := `{"version":"reviewed"}`
	id := seedTheme(t, pool, store, old)
	setFile(t, pool, store, id, `{"version":"unreviewed"}`)
	if _, e := pool.Exec(ctx, "UPDATE themes SET version=2 WHERE id=$1", id); e != nil {
		t.Fatal(e)
	}
	snapshotTheme(t, pool, store, id)
	cache := newCache(pool)
	pinned, e := cache.Load(ctx, store, id, 1)
	if e != nil {
		t.Fatal(e)
	}
	body, e := pinned.GetThemeFile(ctx, "templates/index.json")
	if e != nil || string(body) != old {
		t.Fatalf("old version served new manifest: %q %v", body, e)
	}
	live, e := cache.Load(ctx, store, id, 2)
	if e != nil {
		t.Fatal(e)
	}
	body, _ = live.GetThemeFile(ctx, "templates/index.json")
	if string(body) == old {
		t.Fatal("new version served pinned content")
	}
}

// A second replica's pointer changes (including unpublishing) reach the cache without a notification.
// Using a one-connection pool also proves the watcher releases its connection for ordinary requests.
func TestWatchFollowsCommitsWithOneConnection(t *testing.T) {
	owner := pgtest.Pool(t)
	store := pgtest.Store(t, owner)
	theme := seedTheme(t, owner, store, uuid.NewString())
	cfg := owner.Config()
	cfg.MaxConns = 1
	db, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cache := newCache(db)
	cache.deps.PollInterval = 10 * time.Millisecond
	if _, err = cache.Live(t.Context(), store); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); cache.Watch(ctx) }()
	defer func() { stop(); <-done }()
	if _, err = owner.Exec(ctx, "UPDATE themes SET role='unpublished' WHERE id=$1", theme); err != nil {
		t.Fatal(err)
	}
	tick := time.NewTicker(cache.deps.PollInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatal("unpublishing never reached the replica")
		case <-tick.C:
			if _, err := cache.Live(ctx, store); errors.Is(err, ErrNoLiveTheme) {
				if err := db.Ping(ctx); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
	}
}
