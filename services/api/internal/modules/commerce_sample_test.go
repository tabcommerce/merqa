package modules

import (
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

// Install and open the real starter through the assembly, not a synthetic call to the sample service. The
// store has only its own rows: no connection row exists and no remote endpoint is configured, so the preview
// session, its commerce sample and the developer theme data can only come from PostgreSQL.
func TestStarterPreviewReadsNativeCatalog(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	id := pgtest.Store(t, db)
	s := New(&svc.ServiceContext{DB: db, Assets: assetstore.Dir{Root: t.TempDir()}, Now: time.Now, Logger: slog.New(slog.DiscardHandler), Config: svc.Config{PreviewOrigin: "https://{token}.preview.example"}})
	th, err := s.Themes.InstallStarter(ctx, id, "")
	if err != nil {
		t.Fatal(err)
	}
	open := func(step string) {
		t.Helper()
		session, err := s.Editor.CreatePreviewSession(ctx, id, th.ID, "editor")
		if err != nil || session.ID == uuid.Nil {
			t.Fatalf("open starter (%s): %v", step, err)
		}
		if session.CanCreateTestOrder {
			t.Fatalf("%s: the preview advertised test orders", step)
		}
	}
	// An empty catalog opens: the starter renders its own empty states.
	open("empty catalog")
	page, err := s.ThemeData.Page(ctx, id, data.Context{}, data.PageDataRequest{Route: data.Route{Kind: "shop"}, PerPage: 24})
	if err != nil || page.Collection == nil || page.Collection.ProductCount != 0 || len(page.Collection.Products) != 0 {
		t.Fatalf("shop page of an empty catalog: %+v %v", page, err)
	}

	var cup, variant int64
	if err = db.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,product_kind,status) VALUES('Cup','cup','variable','active') RETURNING id`).Scan(&cup); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(ctx, `INSERT INTO commerce.product_variants(product_id,title,regular_price,status) VALUES($1,'Blue',4.38,'publish') RETURNING id`, cup).Scan(&variant); err != nil {
		t.Fatal(err)
	}
	open("catalog window")

	// The template names the product; the preview's data for that reference is the native row.
	var digest string
	if err := db.QueryRow(ctx, `SELECT encode(sha256,'hex') FROM theme_files WHERE theme_id=$1 AND path='templates/index.json'`, th.ID).Scan(&digest); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Themes.Save(ctx, id, th.ID, []themes.Change{{Path: "templates/index.json", ExpectedSHA256: digest, Content: []byte(fmt.Sprintf(`{"sections":{"cup":{"type":"featured-product","settings":{"product":{"kind":"product","id":"%d"}}}},"order":["cup"]}`, cup))}}); err != nil {
		t.Fatal(err)
	}
	open("referenced product")
	refs, err := s.Themes.PreviewRefs(ctx, id, th.ID, uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	request := data.PageDataRequest{Route: data.Route{Kind: "index"}, PerPage: 24}
	for _, ref := range refs {
		request.Refs = append(request.Refs, data.Ref{Kind: ref.Kind, ID: ref.ID, Full: ref.Full})
	}
	page, err = s.ThemeData.Page(ctx, id, data.Context{}, request)
	if err != nil {
		t.Fatal(err)
	}
	products := page.Resources.Products
	if len(products) != 1 || products[0].ID != fmt.Sprint(cup) || products[0].Slug != "cup" || products[0].PriceMin != 438 || len(products[0].Variants) != 1 || products[0].Variants[0].ID != fmt.Sprint(variant) {
		t.Fatalf("referenced product from native rows: %+v (refs %+v)", products, refs)
	}
}
