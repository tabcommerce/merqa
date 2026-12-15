package fonts

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

func TestLibraryReadsPlatformAndStoreFonts(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, pool)
	add := func(scope string, handle string, style string, weight int, subset string, sum byte) {
		t.Helper()
		var family uuid.UUID
		err := pool.QueryRow(ctx, `SELECT id FROM font_families WHERE handle=$1 AND scope=$2`, handle, scope).Scan(&family)
		if err != nil {
			family = uuid.New()
			if _, err := pool.Exec(ctx, `INSERT INTO font_families(scope,id,handle,name,category,fallback,license,source,status) VALUES($4,$1,$2,$3,'sans_serif','sans-serif','OFL-1.1','test','retired')`, family, handle, strings.ToUpper(handle[:1])+handle[1:], scope); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := pool.Exec(ctx, `INSERT INTO font_faces(family_id,style,weight,subset,unicode_range,sha256,size,format) VALUES($1,$2,$3,$4,'U+0000-00FF',$5,100,'woff2')`, family, style, weight, subset, append(make([]byte, 31), sum)); err != nil {
			t.Fatal(err)
		}
	}
	add("platform", "inter", "normal", 400, "latin", 1)
	add("platform", "inter", "italic", 400, "latin", 2)
	add("store", "custom_brand", "normal", 700, "all", 3)

	s := New(Deps{Queries: sqlc.New(pool), AssetsBaseURL: "https://assets.test/"})
	lib, err := s.Library(ctx, store, []string{"inter", "custom_brand", "custom_secret", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	// Retired platform fonts still render; another store's fonts never do.
	if len(lib) != 2 || len(lib["inter"].Faces) != 2 || lib["custom_brand"].Faces[0].Weight != 700 {
		t.Fatalf("library = %+v", lib)
	}
	if url := lib["inter"].Faces[1].URL; !strings.HasPrefix(url, "https://assets.test/000000") || !strings.HasSuffix(url, "/inter-n4-latin.woff2") {
		t.Fatalf("url = %s", url)
	}
}
