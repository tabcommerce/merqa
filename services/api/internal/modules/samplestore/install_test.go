package samplestore

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/storeidentity"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/rendertest"
)

func TestSampleFilters(t *testing.T) {
	ctx := t.Context()
	db := pgtest.IsolatedPool(t)
	id := uuid.New()
	if err := storeidentity.Init(ctx, db, id, "New"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("ASSETS_DIR", t.TempDir())
	t.Setenv("SAMPLE_STORE_DIR", dir)
	const sample = `{"version":1,"metafield_definitions":[{"owner_type":"product","namespace":"custom","key":"material","name":"Material","value_type":"single_line_text_field","public":true,"filterable":true}],
 "products":[{"name":"Cup","slug":"cup","status":"publish","type":"simple","regular_price":"10","metafields":{"custom.material":"Clay"}}],
 "filters":["custom.material"]}`
	if err := os.WriteFile(filepath.Join(dir, "store.json"), []byte(sample), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Install(ctx, db, id); err != nil {
		t.Fatal(err)
	}
	settings, err := products.New(products.Deps{DB: db}).Discovery(ctx, id)
	if err != nil || len(settings.Filters) != 3 || settings.Filters[2].Key != "metafield:product:custom.material" {
		t.Fatalf("filters %+v: %v", settings.Filters, err)
	}
}

func TestSampleThemeValidatedBeforeCatalogTransaction(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	id := pgtest.Store(t, db)
	dir := t.TempDir()
	t.Setenv("ASSETS_DIR", t.TempDir())
	t.Setenv("SAMPLE_STORE_DIR", dir)
	const sample = `{"version":1,"products":[{"name":"Cup","slug":"cup","status":"publish","type":"simple","regular_price":"10","short_description":"Handmade","description":"Full details"}],"home":{"sections":{"hero":{"type":"hero","settings":{"product":"cup"}}},"order":["hero"]}}`
	if err := os.WriteFile(filepath.Join(dir, "store.json"), []byte(sample), 0600); err != nil {
		t.Fatal(err)
	}
	pool := rendertest.New(t)
	calls := 0
	ctx := client.WithExecutor(t.Context(), func(ctx context.Context, tenant string, build func() ([]byte, error)) ([]byte, error) {
		calls++
		if n := db.Stat().AcquiredConns(); n != 0 {
			t.Errorf("sample validation held %d connection(s)", n)
		}
		return pool.Run(ctx, tenant, build)
	})
	if err := Install(ctx, db, id); err != nil {
		t.Fatal(err)
	}
	if calls < 2 {
		t.Fatalf("expected validation of Base and edits, got %d calls", calls)
	}
	var bound bool
	if err := db.QueryRow(ctx, `SELECT (convert_from(b.body,'UTF8')::jsonb #>> '{sections,hero,settings,product,id}')=p.id::text FROM theme_files f JOIN theme_blobs b USING(sha256) CROSS JOIN commerce.products p WHERE f.path='templates/index.json' AND p.slug='cup'`).Scan(&bound); err != nil || !bound {
		t.Fatalf("sample product binding: %v, %v", bound, err)
	}
	var sources bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (
		SELECT FROM theme_files f JOIN theme_blobs b USING(sha256)
		WHERE f.path='templates/product.json'
		AND convert_from(b.body,'UTF8')::jsonb #>> '{sections,main,blocks,summary,settings,source}'='short'
		AND convert_from(b.body,'UTF8')::jsonb #>> '{sections,main,blocks,details,blocks,description,type}'='_product-description'
	)`).Scan(&sources); err != nil || !sources {
		t.Fatalf("sample must bind both short and full descriptions: %v", err)
	}

}

func TestSampleThemeRefusesInvalidArchive(t *testing.T) {
	ctx := t.Context()
	db := pgtest.IsolatedPool(t)
	id := pgtest.Store(t, db)
	dir := t.TempDir()
	t.Setenv("ASSETS_DIR", t.TempDir())
	t.Setenv("SAMPLE_STORE_DIR", dir)
	t.Setenv("SAMPLE_THEME_ZIP", filepath.Join(dir, "invalid.zip"))
	if err := os.WriteFile(filepath.Join(dir, "store.json"), []byte(`{"version":1,"products":[{"name":"Cup","slug":"cup","status":"publish","type":"simple","regular_price":"10"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "invalid.zip"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Install(ctx, db, id); err == nil {
		t.Fatal("invalid theme silently replaced by the built-in theme")
	}
	var n int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM themes").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
