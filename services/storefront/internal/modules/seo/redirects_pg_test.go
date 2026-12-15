package seo

import (
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

func TestMissingRouteUsesOnlyRegisteredRedirects(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store, source := pgtest.Store(t, db), uuid.New()
	for _, sql := range []string{
		`INSERT INTO commerce.storefront_redirect_versions(source_id,revision,last_id) VALUES($1,1,3)`,
		`INSERT INTO commerce.storefront_redirects(source_id,id,source_path,target,kind,resource_id) VALUES ($1,1,'/legacy','/manual?x=1','manual',0),($1,2,'/elsewhere','https://example.test/path','manual',0),($1,3,'/product-old','','product',13)`,
		`INSERT INTO commerce.conversion_receipts(source_id,category_id,original_path,collection_id) VALUES ($1,7,'/legacy',40),($1,8,'/other',41)`,
	} {
		if _, err := db.Exec(ctx, sql, source); err != nil {
			t.Fatal(err)
		}
	}
	q := sqlc.New(db)
	visible := func(kind string, id int64) (string, error) {
		if kind == "merqa_collection" && id == 41 {
			return "/collections/nouveau", nil
		}
		return "", nil
	}
	for path, want := range map[string]string{"/legacy": "/fr/manual?x=1", "/elsewhere": "https://example.test/path", "/product-old": "", "/other": "", "/other/page/2": "", "/other/page/0": "", "/other/page/01": ""} {
		got, err := MissingRouteRedirect(ctx, q, store, path, "/fr", visible)
		if err != nil || got != want {
			t.Fatalf("%s: got %q %v, want %q", path, got, err, want)
		}
	}
}
