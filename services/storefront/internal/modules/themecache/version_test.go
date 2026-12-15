package themecache

import (
	"testing"
	"time"

	"github.com/google/uuid"

	platformdb "tabcommerce.io/platform/db"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/wake"
)

func TestThemeVersionCheckedLazily(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	id := seedTheme(t, db, store, uuid.NewString())
	c := newCache(db)
	c.deps.PollInterval = 10 * time.Millisecond
	if _, err := c.Live(t.Context(), store); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), "UPDATE themes SET role='unpublished' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * c.deps.PollInterval)
	if _, err := c.Live(t.Context(), store); err != ErrNoLiveTheme {
		t.Fatalf("unpublished theme: %v", err)
	}
}

func TestFirstLiveReadAfterLocalPublication(t *testing.T) {
	seed := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, seed)
	ctx := platformdb.WithCorePool(wake.WithScheduler(t.Context(), wake.New(0)))
	pool, err := platformdb.OpenPool(ctx, platformdb.PoolConfig{DSN: seed.Config().ConnString()})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	id := seedTheme(t, pool, store, uuid.NewString())
	cache := newCache(pool)
	cache.deps.PollInterval = time.Hour
	if _, err := cache.Live(ctx, store); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(wake.WorkerContext(ctx), "UPDATE themes SET role='unpublished' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Live(ctx, store); err != ErrNoLiveTheme {
		t.Fatalf("first request after committed publication saw the old theme: %v", err)
	}
}
