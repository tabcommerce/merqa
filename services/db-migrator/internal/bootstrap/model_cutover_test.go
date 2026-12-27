package bootstrap

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/db-migrator/internal/annotationcopy"
	"tabcommerce.io/platform/schemaversion"
)

// The pre-release order branch forked after 59. Its migration numbers overlap
// the shared-media history but none of those databases has the new gallery.
func TestDistinguishMediaAndAnnotationHistories(t *testing.T) {
	annotationHistory(t, true)
}

func annotationHistory(t *testing.T, checkRefusal bool) (*pgxpool.Pool, string, string) {
	t.Helper()
	db, dir, dsn := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 59))
	up(t)
	t.Setenv("MIGRATIONS_DIR", dir)
	seed(t, db)
	for v := 60; v <= 71; v++ {
		files, err := filepath.Glob(filepath.Join(dir, fmt.Sprintf("%06d_*.up.sql", v+1)))
		if err != nil || len(files) != 1 {
			t.Fatalf("migration %d: %v %v", v+1, files, err)
		}
		sql, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		run(t, db, string(sql)+fmt.Sprintf("\nUPDATE public.schema_migrations SET version=%d", v))
		if !checkRefusal || (v != 60 && v != 71) {
			continue
		}
		for _, args := range [][]string{{"up"}, {"down", "1"}} {
			if err := Run(args); err == nil || !strings.Contains(err.Error(), "shared media") {
				t.Fatalf("version %d, %v should reject an unrelated history before writing: %v", v, args, err)
			}
			got, dirty, err := schemaversion.Applied(t.Context(), db)
			if err != nil || got != v || dirty {
				t.Fatalf("unexpected version %d dirty=%t: %v", got, dirty, err)
			}
			holds(t, db, "original data intact", "SELECT NOT archived AND tags='{}' FROM commerce.orders WHERE id=813")
		}
	}

	return db, dir, dsn
}

func TestCutoverCrashRecovery(t *testing.T) {
	db, dir, dsn := annotationHistory(t, false)
	// Recreate the source ledger from the files used for this fixture. Its
	// independently pinned digest must match the pre-release ledger exactly.
	var ledger strings.Builder
	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		name := filepath.Base(file)
		var v int
		if _, err := fmt.Sscanf(name[:6], "%d", &v); err != nil {
			t.Fatal(err)
		}
		if v == 60 || v > 72 {
			continue
		}
		if v > 60 {
			v--
		}
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&ledger, "%x  %06d%s\n", sha256.Sum256(body), v, name[6:])
	}
	sum := filepath.Join(t.TempDir(), "source.sum")
	if err := os.WriteFile(sum, []byte(ledger.String()), 0600); err != nil {
		t.Fatal(err)
	}
	const store = "61000000-0000-4000-8000-000000000001"
	run(t, db, `INSERT INTO public.store_identity(store_id) VALUES('61000000-0000-4000-8000-000000000001');
		INSERT INTO commerce.customers(id,email) VALUES(210,'buyer@example.test');
		INSERT INTO commerce.company_records(id,name) VALUES(30,'Tea');
		INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES(31,30,'Main','{"buyers":{"210":true}}');
		UPDATE commerce.orders SET archived=true, tags=ARRAY['keep','priority'],customer_id=210,
		 business_purchase='{"location_id":"31","company":"Tea","po":"PO1"}' WHERE id=813;
		INSERT INTO commerce.media_files(id,mime_type,url,alt_text) VALUES (42,'image/png','/cover','Tea');
		UPDATE commerce.products SET images='[{"id":42},{"id":999}]' WHERE id=812`)
	name := db.Config().ConnConfig.Database
	convert := func(identity string) error {
		db.Close()
		err := annotationcopy.Convert(t.Context(), dsn, name, identity, dir, sum)
		var openErr error
		db, openErr = pgxpool.New(t.Context(), dsn)
		if openErr != nil {
			t.Fatal(openErr)
		}
		t.Cleanup(db.Close)
		return err
	}
	// Do not attempt DDL with a live application connection on the copy.
	if err := annotationcopy.Convert(t.Context(), dsn, name, store, dir, sum); err == nil || !strings.Contains(err.Error(), "other clients") {
		t.Fatalf("accepted active source: %v", err)
	}
	if err := convert("61000000-0000-4000-8000-000000000002"); err == nil || !strings.Contains(err.Error(), "identity") {
		t.Fatalf("wrong identity: %v", err)
	}
	run(t, db, "UPDATE public.schema_migrations SET dirty=true")
	if err := convert(store); err == nil || !strings.Contains(err.Error(), "clean annotation") {
		t.Fatalf("dirty history: %v", err)
	}
	run(t, db, "UPDATE public.schema_migrations SET dirty=false")
	if err := convert(store); err == nil || !strings.Contains(err.Error(), "could not be verified") {
		t.Fatalf("dangling image must roll back conversion: %v", err)
	}
	holds(t, db, "failed conversion preserves schema, data, sequence and journal",
		`SELECT to_regclass('commerce.product_media') IS NULL AND version=71 AND NOT dirty
		AND (SELECT images->1->>'id'='999' FROM commerce.products WHERE id=812)
		AND (SELECT last_value=1 AND NOT is_called FROM commerce.media_files_id_seq)
		FROM public.schema_migrations`)
	run(t, db, `UPDATE commerce.products SET images='[{"id":42}]' WHERE id=812;
	  CREATE FUNCTION public.fail_publish() RETURNS trigger LANGUAGE plpgsql AS $$
	  BEGIN RAISE EXCEPTION 'interrupted before publication'; END $$;
	  CREATE TRIGGER fail_publish BEFORE UPDATE ON public.schema_migrations
	  FOR EACH ROW EXECUTE FUNCTION public.fail_publish()`)
	if err := convert(store); err == nil || !strings.Contains(err.Error(), "interrupted before publication") {
		t.Fatalf("interruption was not reached: %v", err)
	}
	holds(t, db, "interruption leaves old history intact",
		`SELECT version=71 AND NOT dirty AND to_regclass('commerce.product_media') IS NULL
		AND (SELECT last_value=1 AND NOT is_called FROM commerce.media_files_id_seq)
		AND (SELECT images->0->>'id'='42' FROM commerce.products WHERE id=812)
		FROM public.schema_migrations`)
	run(t, db, "DROP TRIGGER fail_publish ON public.schema_migrations; DROP FUNCTION public.fail_publish()")
	if err := convert(store); err != nil {
		t.Fatal(err)
	}
	if err := convert(store); err == nil {
		t.Fatal("accepted a second media conversion")
	}
	holds(t, db, "gallery, buyer and annotations survive the offline conversion",
		`SELECT archived AND tags=ARRAY['keep','priority'] AND commerce.product_cover_url(812)='/cover'
		  AND business_purchase->>'po'='PO1' AND customer_id=210
		  AND (SELECT version=72 AND NOT dirty FROM public.schema_migrations)
		  AND (SELECT purchasing->'buyers' ? '210' FROM commerce.company_records WHERE id=31)
		FROM commerce.orders WHERE id=813`)
	converted := schemaDump(t, dsn)
	_, freshDir, freshDSN := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, freshDir, 72))
	up(t)
	if !bytes.Equal(converted, schemaDump(t, freshDSN)) {
		t.Fatal("converted schema differs from a clean install at 72")
	}
}

func commerceAudit(t *testing.T, db *pgxpool.Pool, recognized bool) string {
	t.Helper()
	sql, err := os.ReadFile("../../../../db/commerce-audit.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	if _, err := tx.Exec(t.Context(), "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY"); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Recognized bool
		Facts      json.RawMessage
		Review     struct {
			Refunds int `json:"refund_mismatches"`
		}
	}
	if err := tx.QueryRow(t.Context(), string(sql)).Scan(&report); err != nil {
		t.Fatal(err)
	}
	if report.Recognized != recognized || len(report.Facts) == 0 || report.Review.Refunds != 0 {
		t.Fatalf("unexpected commerce audit: %+v", report)
	}
	return string(report.Facts)
}

func TestFreshAndUpgradeConverge(t *testing.T) {
	db, dir, dsn := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 59))
	up(t)
	seed(t, db)
	run(t, db, `INSERT INTO commerce.media_files(id,mime_type,url,alt_text) VALUES(42,'image/png','/tea','Tea');
 UPDATE commerce.products SET images='[{"id":42}]' WHERE id=812`)
	originalFacts := commerceAudit(t, db, true)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 60))
	up(t)
	commerceAudit(t, db, true)
	holds(t, db, "shared media installed at 60", `SELECT commerce.product_cover_url(812)='/tea'`)
	// The gallery alone cannot prove the journal position. A database
	// claiming annotations without either column must not begin the next step.
	run(t, db, "UPDATE public.schema_migrations SET version=61")
	commerceAudit(t, db, false)
	t.Setenv("MIGRATIONS_DIR", dir)
	if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), "shared media") {
		t.Fatalf("accepted forged journal: %v", err)
	}
	holds(t, db, "refusal did not start migration 62", `SELECT version=61 AND NOT dirty AND to_regclass('commerce.option_swatches') IS NULL FROM public.schema_migrations`)
	run(t, db, "UPDATE public.schema_migrations SET version=60")
	up(t)
	if originalFacts != commerceAudit(t, db, true) {
		t.Fatal("commerce facts changed across upgrade")
	}
	holds(t, db, "mainline gallery and order retained", `SELECT commerce.product_cover_url(812)='/tea'
 AND NOT archived AND tags='{}' AND NOT guest_checkout AND business_purchase='{}' FROM commerce.orders WHERE id=813`)
	upgraded := schemaDump(t, dsn)
	_, _, fresh := upgradeDB(t)
	up(t)
	if !bytes.Equal(upgraded, schemaDump(t, fresh)) {
		t.Fatal("upgrade from 59 through shared media diverged from a fresh install")
	}
}
