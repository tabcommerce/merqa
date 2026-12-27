package bootstrap

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/schemaversion"
)

// Start both paths on empty databases so future real appends run after the frozen seed.
func upgradeDB(t *testing.T) (*pgxpool.Pool, string, string) {
	t.Helper()
	owner := pgtest.DB(t)
	name := "freeze_" + strings.ToLower(rand.Text())
	if _, err := owner.Exec(t.Context(), "CREATE DATABASE "+name+" TEMPLATE template0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := owner.Exec(context.Background(), "DROP DATABASE "+name); err != nil {
			t.Error(err)
		}
	})
	target, err := url.Parse(owner.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	target.Path = "/" + name
	query := target.Query()
	query.Del("dbname")
	target.RawQuery = query.Encode()
	dsn := target.String()
	db, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	dir := t.TempDir()
	t.Setenv("POSTGRES_DSN", dsn)
	t.Setenv("DB_ROLES", "")
	t.Setenv("MIGRATIONS_DIR", dir)
	migrations, err := filepath.Abs("../../../../db/migrations")
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(migrations, "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range files {
		if err := os.Symlink(src, filepath.Join(dir, filepath.Base(src))); err != nil {
			t.Fatal(err)
		}
	}
	return db, dir, dsn
}

func fixtureSQL(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata/upgrade", name+".sql"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func installAppend(t *testing.T, dir, sql string) {
	t.Helper()
	for kind, body := range map[string]string{"up": sql, "down": "DROP TABLE public.upgrade_product_names; ALTER TABLE commerce.products DROP COLUMN packing_group;"} {
		name := fmt.Sprintf("%06d_fixture.%s.sql", schemaversion.Head+1, kind)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func schemaDump(t *testing.T, dsn string) []byte {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "pg_dump", "--schema-only", "--no-owner", "--no-acl", "--restrict-key=SchemaFreeze", dsn)
	b, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func seed(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	if _, err := db.Exec(t.Context(), fixtureSQL(t, "seed")); err != nil {
		t.Fatal(err)
	}
}

func snapshot(t *testing.T, db *pgxpool.Pool) string {
	t.Helper()
	var result string
	if err := db.QueryRow(t.Context(), `SELECT jsonb_build_array(
 (select to_jsonb(p)-'packing_group'-'attributes'-'images' from commerce.products p where id=812),
 (select to_jsonb(o)-'archived'-'tags'-'guest_checkout'-'business_purchase' - ARRAY['shop_currency','shop_price_decimals','shop_total_minor','shop_subtotal_minor',
   'shop_discount_minor','shop_discount_tax_minor','shop_shipping_minor','shop_shipping_tax_minor','shop_tax_minor','shop_refunded_minor']
  from commerce.orders o where id=813),
 (select to_jsonb(d) from commerce.discounts d where id=814),
 (select to_jsonb(k) from public.klaviyo_settings k),
 (select to_jsonb(c) from commerce.payment_captures c where source='fixture')
 )::text`).Scan(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

func up(t *testing.T) {
	t.Helper()
	if err := Run([]string{"up"}); err != nil {
		t.Fatal(err)
	}
}

func TestFailedAppendMigrationReturnsToPreviousVersion(t *testing.T) {
	db, dir, dsn := upgradeDB(t)
	up(t)
	seed(t, db)
	before := schemaDump(t, dsn)
	data := snapshot(t, db)
	sql := fixtureSQL(t, "append")
	installAppend(t, dir, sql+"UPDATE commerce.products SET title='lost'; SELECT 1/0;")
	if err := Run([]string{"up"}); err == nil {
		t.Fatal("failed migration returned success")
	}
	if err := schemaversion.Check(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, schemaDump(t, dsn)) || data != snapshot(t, db) {
		t.Fatal("failed migration changed schema or data")
	}
	installAppend(t, dir, sql)
	up(t)
}

func TestUpgradeFromFrozenBaselineMatchesFreshInstall(t *testing.T) {
	db, dir, dsn := upgradeDB(t)
	// Seed at version one, even after later real migrations enter the tree.
	baseline := t.TempDir()
	names, _ := filepath.Glob(filepath.Join(dir, "000001_*.sql"))
	for _, n := range names {
		if err := os.Symlink(n, filepath.Join(baseline, filepath.Base(n))); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("MIGRATIONS_DIR", baseline)
	up(t)
	seed(t, db)
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.orders(id,order_state,billing_address) VALUES
      (815,'processing','{"email":" Guest@example.test "}'),
      (816,'completed','{"email":"guest@example.test"}'),
      (817,'checkout-draft','{"email":"draft@example.test"}')`); err != nil {
		t.Fatal(err)
	}
	data := snapshot(t, db)
	t.Setenv("MIGRATIONS_DIR", dir)
	sql := fixtureSQL(t, "append")
	installAppend(t, dir, sql)
	up(t)
	if data != snapshot(t, db) {
		t.Fatal("upgrade changed original rows")
	}
	holds(t, db, "legacy order has no inferred accounting currency or amounts", `
		SELECT num_nonnulls(shop_currency,shop_price_decimals,shop_total_minor,shop_subtotal_minor,
		    shop_discount_minor,shop_discount_tax_minor,shop_shipping_minor,shop_shipping_tax_minor,
		    shop_tax_minor,shop_refunded_minor)=0 FROM commerce.orders WHERE id=813`)
	var defaultsOK bool
	if err := db.QueryRow(t.Context(), "SELECT NOT archived AND tags = '{}'::text[] AND NOT guest_checkout AND customer_id IS NULL AND business_purchase = '{}'::jsonb FROM commerce.orders WHERE id=813").Scan(&defaultsOK); err != nil || !defaultsOK {
		t.Fatalf("existing order should remain active and untagged after upgrade: %v", err)
	}
	if err := db.QueryRow(t.Context(), `SELECT count(*)=2 AND count(DISTINCT c.id)=1
      AND (SELECT billing_address->>'email'=' Guest@example.test ' FROM commerce.orders WHERE id=815)
      AND (SELECT customer_id IS NULL AND NOT guest_checkout FROM commerce.orders WHERE id=817)
      AND NOT EXISTS (SELECT FROM commerce.customers WHERE email='draft@example.test')
      FROM commerce.orders o JOIN commerce.customers c ON o.customer_id=c.id
      WHERE o.id IN(815,816) AND o.guest_checkout AND c.email='guest@example.test' AND NOT c.accepts_marketing`).Scan(&defaultsOK); err != nil || !defaultsOK {
		t.Fatalf("guest profiles or historical billing data changed unexpectedly: %v", err)
	}
	var title string
	if err := db.QueryRow(t.Context(), "SELECT title FROM public.upgrade_product_names WHERE id=812").Scan(&title); err != nil || title != "Tea" {
		t.Fatalf("backfill: %q, %v", title, err)
	}
	holds(t, db, "unillustrated product has an empty gallery", `SELECT commerce.product_images(812)='[]'::jsonb`)
	upgraded := schemaDump(t, dsn)
	_, freshDir, freshDSN := upgradeDB(t)
	installAppend(t, freshDir, sql)
	up(t)
	if !bytes.Equal(upgraded, schemaDump(t, freshDSN)) {
		t.Fatal("upgraded schema differs from fresh install")
	}
}

func TestEscapedTransactionKeepsDirtyVersion(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	up(t)
	installAppend(t, dir, "CREATE TABLE public.committed_fixture(id integer); COMMIT; SELECT 1/0;")
	if err := Run([]string{"up"}); err == nil {
		t.Fatal("expected an error")
	}
	var dirty, committed bool
	if err := db.QueryRow(t.Context(), "SELECT dirty,to_regclass('public.committed_fixture') IS NOT NULL FROM public.schema_migrations").Scan(&dirty, &committed); err != nil || !dirty || !committed {
		t.Fatalf("dirty=%v committed=%v err=%v", dirty, committed, err)
	}
	if err := Run([]string{"up"}); err == nil {
		t.Fatal("retry cleared preexisting dirty state")
	}
}

func TestDeferredMigrationFailureRestoresPriorVersion(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	up(t)
	installAppend(t, dir, `CREATE TABLE public.defer_migration_probe (code integer, UNIQUE(code) DEFERRABLE INITIALLY DEFERRED);
		INSERT INTO public.defer_migration_probe VALUES (3),(3);`)
	if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), "23505") {
		t.Fatalf("expected deferred uniqueness failure: %v", err)
	}
	var absent bool
	if err := db.QueryRow(t.Context(), "SELECT to_regclass('public.defer_migration_probe') IS NULL").Scan(&absent); err != nil || !absent {
		t.Fatalf("staging table survived rollback: absent=%v err=%v", absent, err)
	}
	if err := schemaversion.Check(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	installAppend(t, dir, fixtureSQL(t, "append"))
	up(t)
}

func TestConnectionLossAtCommitKeepsDirtyVersion(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	up(t)
	installAppend(t, dir, `CREATE TABLE public.commit_probe(id integer);
	CREATE FUNCTION public.end_fixture_session() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
		PERFORM pg_terminate_backend(pg_backend_pid());
		RETURN NEW;
	END $$;
	CREATE CONSTRAINT TRIGGER end_fixture_session AFTER INSERT ON public.commit_probe
	DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION public.end_fixture_session();
	INSERT INTO public.commit_probe VALUES (1);`)
	if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), "57P01") || !strings.Contains(err.Error(), "restore the pre-upgrade backup") {
		t.Fatalf("expected recovery guidance after connection loss: %v", err)
	}
	var version int
	var dirty bool
	if err := db.QueryRow(t.Context(), "SELECT version,dirty FROM public.schema_migrations").Scan(&version, &dirty); err != nil || version != schemaversion.Head+1 || !dirty {
		t.Fatalf("version=%d dirty=%v err=%v", version, dirty, err)
	}
	if err := Run([]string{"up"}); err == nil {
		t.Fatal("retry accepted a dirty version")
	}
}
