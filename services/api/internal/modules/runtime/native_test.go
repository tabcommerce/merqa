package runtime

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
)

// marketsFixture is the document the Storefront's own directory test derives from
// (services/storefront/internal/modules/markets/directory_test.go); the two rules must agree on it.
const marketsFixture = `[
 {"id":"us","name":"United States","primary":true,"active":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none","languages":["en_US","es_ES"]},
 {"id":"fr","name":"France","active":true,"countries":["FR"],"currency":"EUR","currency_decimals":2,"rate":"0.9","rounding":"none","languages":["fr_FR","en_US"],"parent_id":"us","inheritance":{"currency":"custom","catalogs":"inherit","domain_language":"custom","shipping":"inherit"}},
 {"id":"be","name":"Belgium","active":true,"countries":["BE"],"currency":"EUR","currency_decimals":2,"rate":"0.9","rounding":"none","languages":["fr_FR"],"parent_id":"fr","inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"custom"}},
 {"id":"jp","name":"Japan","active":false,"countries":["JP"],"currency":"JPY","currency_decimals":0,"rate":"150","rounding":"none","languages":["ja"],"parent_id":"us","inheritance":{"currency":"custom","catalogs":"inherit","domain_language":"custom","shipping":"inherit"}}
]`

type fixture struct {
	db    *pgxpool.Pool
	store uuid.UUID
	svc   *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{db: pgtest.Pool(t)}
	f.store = pgtest.Store(t, f.db)
	f.svc = New(Deps{DB: f.db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	return f
}

func (f *fixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.db.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// save stores a markets document and advances the runtime revision, as the markets module does in one
// transaction.
func (f *fixture) save(t *testing.T, markets string) {
	t.Helper()
	f.exec(t, `INSERT INTO store_markets ( markets) VALUES ( $1::jsonb) ON CONFLICT (singleton) DO UPDATE SET markets = EXCLUDED.markets, version = store_markets.version + 1`, markets)
	f.exec(t, `INSERT INTO store_runtime ( revision) VALUES ( 1) ON CONFLICT (singleton) DO UPDATE SET revision = store_runtime.revision + 1`)
}

func (f *fixture) stored(t *testing.T) (revision, delivered, directoryRevision int64, dir data.MarketDirectory) {
	t.Helper()
	var raw []byte
	if err := f.db.QueryRow(context.Background(), `SELECT revision, delivered_revision, directory_revision, directory FROM store_runtime WHERE true`).Scan(&revision, &delivered, &directoryRevision, &raw); err != nil {
		t.Fatal(err)
	}
	if raw != nil {
		if err := json.Unmarshal(raw, &dir); err != nil {
			t.Fatalf("stored directory %s: %v", raw, err)
		}
	}
	return revision, delivered, directoryRevision, dir
}

// The store's runtime is compiled from its own rows: a store with no Woo connection at all (the table
// holds no row for it, and the service has no client to call one) applies its revision and derives the
// storefront market directory from the markets document. This replaces the Bridge apply that answered
// with the directory.
func TestRuntimeManifestNeedsNoBridge(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	var connections int
	if err := f.db.QueryRow(ctx, `SELECT (to_regclass('woo_connections') IS NOT NULL)::int`).Scan(&connections); err != nil || connections != 0 {
		t.Fatalf("the store must have no Woo connection: %d %v", connections, err)
	}

	// Nothing saved yet: nothing to apply, and the directory is empty.
	if err := f.svc.Deliver(ctx, f.store); err != nil {
		t.Fatal(err)
	}
	if dir, err := f.svc.Directory(ctx, f.store); err != nil || len(dir.Markets) != 0 {
		t.Fatalf("before the first save: %+v %v", dir, err)
	}

	f.save(t, marketsFixture)
	if revision, delivered, _, _ := f.stored(t); revision != 1 || delivered != 0 {
		t.Fatalf("a saved change is pending until applied: revision %d delivered %d", revision, delivered)
	}
	if err := f.svc.Deliver(ctx, f.store); err != nil {
		t.Fatal(err)
	}
	revision, delivered, directoryRevision, stored := f.stored(t)
	if revision != 1 || delivered != 1 || directoryRevision != 1 {
		t.Fatalf("applied state: revision %d delivered %d directory %d", revision, delivered, directoryRevision)
	}
	dir, err := f.svc.Directory(ctx, f.store)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*dir, stored) {
		t.Fatalf("Directory must return the stored directory: %+v vs %+v", dir, stored)
	}
	if len(dir.Markets) != 2 || dir.Markets[0].ID != "us" || dir.Markets[1].ID != "fr" {
		t.Fatalf("storefront markets %+v", dir.Markets)
	}
	if got, want := dir.Markets[1].Paths, []data.MarketPath{{Locale: "fr_FR", Prefix: "/fr"}, {Locale: "en_US", Prefix: "/fr/en"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("market paths %+v", got)
	}

	// A later save is applied at its own revision.
	f.save(t, `[{"id":"us","name":"Only","primary":true,"countries":["US"],"currency":"USD","languages":["en_US"]}]`)
	if err := f.svc.Deliver(ctx, f.store); err != nil {
		t.Fatal(err)
	}
	if revision, delivered, directoryRevision, stored := f.stored(t); revision != 2 || delivered != 2 || directoryRevision != 2 || len(stored.Markets) != 1 || stored.Markets[0].Name != "Only" {
		t.Fatalf("second apply: %d %d %d %+v", revision, delivered, directoryRevision, stored)
	}
}

// A revision advanced outside the API (the hourly FX sync bumps it without applying) is applied by the
// next reader that settles the store; a settled store is left alone.
func TestSettleAppliesARevisionAdvancedElsewhere(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	if changed, err := f.svc.Settle(ctx, f.store); err != nil || changed {
		t.Fatalf("a store that never saved has nothing to settle: %v %v", changed, err)
	}
	f.save(t, marketsFixture)
	if changed, err := f.svc.Settle(ctx, f.store); err != nil || !changed {
		t.Fatalf("a pending store is settled: %v %v", changed, err)
	}
	f.exec(t, `UPDATE store_runtime SET revision = revision + 1 WHERE true`)
	if changed, err := f.svc.Settle(ctx, f.store); err != nil || !changed {
		t.Fatalf("a bump made elsewhere is settled: %v %v", changed, err)
	}
	if revision, delivered, directoryRevision, _ := f.stored(t); revision != 2 || delivered != 2 || directoryRevision != 2 {
		t.Fatalf("settled state %d %d %d", revision, delivered, directoryRevision)
	}
	if changed, err := f.svc.Settle(ctx, f.store); err != nil || changed {
		t.Fatalf("a settled store is left alone: %v %v", changed, err)
	}
}

// A derivation that finishes late never replaces the directory of a newer revision, and never lowers the
// applied revision.
func TestAnOlderDerivationNeverReplacesANewerDirectory(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	f.save(t, marketsFixture)
	f.save(t, marketsFixture)
	if err := f.svc.Deliver(ctx, f.store); err != nil {
		t.Fatal(err)
	}
	stale := []byte(`{"markets":[{"id":"us","name":"stale","primary":true,"countries":["US"],"currency":"USD","languages":["en_US"],"paths":[{"locale":"en_US","prefix":""}]}]}`)
	if err := sqlc.New(f.db).RecordRuntimeDelivery(ctx, sqlc.RecordRuntimeDeliveryParams{Revision: 1, Directory: stale}); err != nil {
		t.Fatal(err)
	}
	if _, delivered, directoryRevision, stored := f.stored(t); delivered != 2 || directoryRevision != 2 || stored.Markets[0].Name != "United States" {
		t.Fatalf("a late derivation of revision 1 changed the state: %d %d %+v", delivered, directoryRevision, stored.Markets[0])
	}
}

// A markets document that cannot be read leaves the store pending with its last directory, and the error
// reaches the caller.
func TestAnUnreadableDocumentLeavesTheStorePending(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	f.save(t, marketsFixture)
	if err := f.svc.Deliver(ctx, f.store); err != nil {
		t.Fatal(err)
	}
	f.save(t, `[{"id":"a"},{"id":"a"}]`)
	if err := f.svc.Deliver(ctx, f.store); err == nil {
		t.Fatal("a document with duplicate market ids must not be applied")
	}
	if revision, delivered, directoryRevision, stored := f.stored(t); revision != 2 || delivered != 1 || directoryRevision != 1 || len(stored.Markets) != 2 {
		t.Fatalf("state after a refused apply: %d %d %d %+v", revision, delivered, directoryRevision, stored)
	}
}

// The directory rule is the Storefront's: same fixture, same outcome as
// TestBuildDirectoryDerivesStorefrontMarketsAndPrefixes there.
func TestBuildDirectoryMatchesTheStorefrontRule(t *testing.T) {
	dir, err := BuildDirectory([]byte(marketsFixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(dir.Markets) != 2 || dir.Markets[0].ID != "us" || dir.Markets[1].ID != "fr" {
		t.Fatalf("markets %+v", dir.Markets)
	}
	if got, want := dir.Markets[0].Paths, []data.MarketPath{{Locale: "en_US", Prefix: ""}, {Locale: "es_ES", Prefix: "/es"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("primary paths %+v", got)
	}
	if got := dir.Markets[1].Countries; !reflect.DeepEqual(got, []string{"FR", "BE"}) {
		t.Fatalf("a delivery-only market adds its countries to the storefront market above it: %v", got)
	}
	if !reflect.DeepEqual(dir.InactivePrefixes, []string{"/jp"}) {
		t.Fatalf("inactive prefixes %v", dir.InactivePrefixes)
	}
	if empty, err := BuildDirectory(nil); err != nil || len(empty.Markets) != 0 {
		t.Fatalf("a store without markets has an empty directory: %+v %v", empty, err)
	}
	if _, err := BuildDirectory([]byte(`[{"id":"a"},{"id":"a"}]`)); err == nil {
		t.Fatal("duplicate market ids must be refused")
	}
	if _, err := storedDirectory([]byte(`[{"id":"us","primary":true,"name":"` + strings.Repeat("x", data.MaxMarketDirectoryBytes) + `"}]`)); err == nil {
		t.Fatal("a directory over the size limit must be refused")
	}
}
