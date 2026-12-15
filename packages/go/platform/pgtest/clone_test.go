package pgtest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

func databaseOf(t *testing.T, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) string {
	t.Helper()
	var name string
	if err := q.QueryRow(context.Background(), `SELECT current_database()`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	return name
}

// CASE-S0A-CLONE-ISOLATED.
func TestTemplateClonesAreIsolatedAndReclaimed(t *testing.T) {
	ctx := context.Background()
	shared := FreshDB(t)
	store := Store(t, shared)
	var first string
	t.Run("first", func(t *testing.T) {
		db := DB(t)
		first = databaseOf(t, db)
		if first == Database {
			t.Fatal("DB must not hand out the shared test database")
		}
		var copied bool
		if err := db.QueryRow(ctx, "SELECT EXISTS (SELECT FROM store_identity WHERE store_id=$1)", store).Scan(&copied); err != nil || copied {
			t.Fatalf("shared store leaked into clone (%v, %v)", copied, err)
		}
		root, err := repoRoot()
		if err != nil {
			t.Fatal(err)
		}
		if err := CheckSchema(ctx, db, root+"/db/migrations"); err != nil {
			t.Fatalf("a clone carries the migrated schema: %v", err)
		}
		// The whole database is the test's: no store row hides these writes.
		if _, err := db.Exec(ctx, `INSERT INTO stores (name) VALUES ('first clone only')`); err != nil {
			t.Fatal(err)
		}
		t.Run("subtest shares it", func(t *testing.T) {
			if got := databaseOf(t, DB(t)); got != first {
				t.Fatalf("subtest database = %s, want the parent's %s", got, first)
			}
		})
		if got := databaseOf(t, FreshDB(t)); got == first {
			t.Fatal("FreshDB must not share the test's database")
		}
	})
	t.Run("second", func(t *testing.T) {
		db := DB(t)
		if got := databaseOf(t, db); got == first {
			t.Fatal("a later test must not get the earlier test's database")
		}
		var stores int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM stores WHERE name = 'first clone only'`).Scan(&stores); err != nil || stores != 0 {
			t.Fatalf("the first test's store is visible in the second test's database (%d, %v)", stores, err)
		}
	})
	var left bool
	if err := mustCloner(t).admin.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_database WHERE datname = $1)`, first).Scan(&left); err != nil || left {
		t.Fatalf("the first test's database outlived it (%v, %v)", left, err)
	}
}

func TestPoolUsesWholeDatabaseClone(t *testing.T) {
	pool := Pool(t)
	own := databaseOf(t, pool)
	if own == Database {
		t.Fatal("Pool under test isolation must be a clone")
	}
	if got := databaseOf(t, Pool(t)); got != own {
		t.Fatalf("a second Pool in the test = %s, want %s", got, own)
	}
	if got := databaseOf(t, IsolatedPool(t)); got == own || got == Database {
		t.Fatalf("IsolatedPool = %s, want a clone of its own", got)
	}
	cfg, err := pgx.ParseConfig(pool.Config().ConnString())
	if err != nil || cfg.Database != own {
		t.Fatalf("pool DSN must name its clone: %v", err)
	}
	dsn, err := DSNFor(t)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	if got := databaseOf(t, conn); got != own {
		t.Fatalf("DSNFor names %s, want the test's database %s", got, own)
	}
}

// BenchmarkTemplateClone is CASE-S0A-CLONE-COST: one clone and its drop, serial.
func BenchmarkTemplateClone(b *testing.B) {
	c, err := theCloner()
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	for b.Loop() {
		name, err := c.create(ctx)
		if err != nil {
			b.Fatal(err)
		}
		if err := c.drop(name); err != nil {
			b.Fatal(err)
		}
	}
}
