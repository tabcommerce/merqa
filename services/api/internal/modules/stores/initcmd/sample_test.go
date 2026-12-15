package initcmd

import (
	"image"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/storeidentity"
)

func TestSamples(t *testing.T) {
	for _, tc := range []struct{ name, root string }{{"fixture", "../../../../testdata/sample-store"}, {"shipped", "../../../../../../sample-store"}} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := exec.LookPath("convert"); err != nil && tc.name == "shipped" {
				t.Skip("its WebP pictures need the release image's ImageMagick")
			}
			ctx := t.Context()
			db := pgtest.IsolatedPool(t)
			id := uuid.New()
			if err := storeidentity.Init(ctx, db, id, "New"); err != nil {
				t.Fatal(err)
			}
			t.Setenv("ASSETS_DIR", t.TempDir())
			t.Setenv("SAMPLE_STORE_DIR", tc.root)
			run := func() {
				t.Helper()
				if err := Run(ctx, db, id.String(), []string{"--sample"}, io.Discard); err != nil {
					t.Fatal(err)
				}
			}
			run()
			run()
			var n int
			var enabled bool
			if err := db.QueryRow(ctx, "SELECT (SELECT count(*) FROM commerce.products),sample_payment FROM stores").Scan(&n, &enabled); err != nil || n == 0 || !enabled {
				t.Fatal(n, enabled, err)
			}
			svc := stores.New(stores.Deps{DB: db})
			setup := func() stores.SetupSettings {
				t.Helper()
				s, err := svc.SetupPrefill(ctx, uuid.Nil, true)
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			if s := setup(); !s.Sample || s.OwnProducts {
				t.Fatalf("a new sample store: %+v", s)
			}
			if _, err := db.Exec(ctx, "INSERT INTO commerce.products(title,slug,product_kind,status) VALUES('Mine','mine','simple','active')"); err != nil {
				t.Fatal(err)
			}
			if s := setup(); !s.OwnProducts {
				t.Fatal("the merchant's own product is not counted")
			}
			if _, err := db.Exec(ctx, "UPDATE stores SET password_enabled=false; UPDATE stores SET password_enabled=true; DELETE FROM commerce.products"); err != nil {
				t.Fatal(err)
			}
			run()
			if err := db.QueryRow(ctx, "SELECT (SELECT count(*) FROM commerce.products),sample_payment FROM stores").Scan(&n, &enabled); err != nil || n != 0 || enabled {
				t.Fatal(n, enabled, err)
			}
		})
	}
}

func TestProviderClosesSamplePayment(t *testing.T) {
	ctx := t.Context()
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	_, err := db.Exec(ctx, `UPDATE stores SET password_enabled=true,samples_installed=true,sample_payment=true;
 INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed,checkout_selection)
 VALUES('paypal','test',1,repeat('a',64),'demo','sealed','selected');
 UPDATE commerce.payment_grants SET checkout_selection='disabled'`)
	if err != nil {
		t.Fatal(err)
	}
	var enabled bool
	if err = db.QueryRow(ctx, "SELECT sample_payment FROM stores").Scan(&enabled); err != nil || enabled {
		t.Fatal(enabled, err)
	}
}

func TestEmptyTrial(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	id := pgtest.Store(t, db)
	t.Setenv("ASSETS_DIR", t.TempDir())
	for range 2 {
		if err := Run(t.Context(), db, id.String(), []string{"--base", "--primary-domain", "localhost"}, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	var ok bool
	if err := db.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM themes)=1 AND NOT EXISTS(SELECT FROM commerce.products) AND NOT sample_payment FROM stores").Scan(&ok); err != nil || !ok {
		t.Fatal(err)
	}
}

func TestSampleRetry(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	id := pgtest.Store(t, db)
	dir := t.TempDir()
	t.Setenv("SAMPLE_STORE_DIR", dir)
	t.Setenv("ASSETS_DIR", t.TempDir())
	f, err := os.Create(filepath.Join(dir, "cup.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err = png.Encode(f, image.NewRGBA(image.Rect(0, 0, 20, 20))); err != nil {
		t.Fatal(err)
	}
	f.Close()
	const doc = `{"version":1,"products":[{"slug":"cup","name":"Cup","type":"simple","regular_price":"10","status":"publish","images":["cup.png"]}],"alt":{"cup.png":"Cup"},"collections":[{"slug":"cups","title":"Cups","status":"publish","products":["cup"]}],"menus":[{"slug":"main-menu","title":"Main","items":[{"key":"cups","title":"Cups","kind":"collection","resource":"cups"}]},{"slug":"footer","title":"Shop","items":[{"key":"all","title":"All","kind":"custom","url":"/collections/all/"}]}]}`
	run := func(body string) error {
		if err := os.WriteFile(filepath.Join(dir, "store.json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return Run(t.Context(), db, id.String(), []string{"--sample"}, io.Discard)
	}
	if err := run(strings.Replace(doc, "cup.png", "missing.png", 1)); err == nil || !strings.Contains(err.Error(), "missing.png") {
		t.Fatalf("missing file: %v", err)
	}
	var themes int
	if err := db.QueryRow(t.Context(), "select count(*) from themes").Scan(&themes); err != nil || themes != 0 {
		t.Fatal("missing files must fail before setup", themes, err)
	}
	for _, bad := range []string{strings.Replace(doc, "cup.png", "../cup.png", 1), strings.Replace(doc, `["cup"]`, `["missing"]`, 1), strings.Replace(doc, "10", "10.1234567", 1)} {
		if err := run(bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	var n int
	if err = db.QueryRow(t.Context(), "select count(*) from commerce.products").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if err = run(doc); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(t.Context(), "select count(*) from commerce.media_files").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	// Base's header and footer show the imported menus, which its own files leave unset.
	menus := `select count(*) from theme_files f join theme_blobs b using (sha256)
 where f.path in ('sections/header-group.json','sections/footer-group.json') and convert_from(b.body,'UTF8')::jsonb @? '$.**.menu ? (@.kind == "menu")' `
	if err = db.QueryRow(t.Context(), menus).Scan(&n); err != nil || n != 2 {
		t.Fatal("menus in the theme", n, err)
	}
	// Simulate a merchant catalog without an import receipt.
	if _, err = db.Exec(t.Context(), "update stores set samples_installed=false"); err != nil {
		t.Fatal(err)
	}
	if err = run("broken"); err != nil {
		t.Fatal("inspected sample files in populated store", err)
	}
}
