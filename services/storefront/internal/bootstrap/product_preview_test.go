package bootstrap

import (
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/svc"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

func TestDraftProductPreview(t *testing.T) {
	db := pgtest.Pool(t)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	const host = "shop.test"
	store, theme := seedStore(t, db, host, "Demo", func(files map[string][]byte) {
		const section = "sections/main-product.liquid"
		files[section] = append([]byte(`{% if product.price == nil and product.available == false %}unpriced-and-unavailable{% endif %}`), files[section]...)
	})
	fixture := nativefixture.Store{T: t, DB: db, ID: store}
	fixture.Markets(strings.Replace(nativefixture.USMarket, `"catalogs":"inherit"`, `"catalogs":"custom"`, 1))
	product := fixture.ID64(`INSERT INTO commerce.products(title, slug, product_kind, status, online_store)
 VALUES ('Linen Studio Shirt', 'linen-studio-shirt', 'simple', 'draft', false) RETURNING id`)
	// The French catalog excludes the draft even when the editor can preview it at home.
	fixture.Exec(`WITH seed AS (INSERT INTO commerce.catalog_settings DEFAULT VALUES RETURNING version)
 SELECT commerce.replace_catalogs($1::jsonb) FROM seed`, fmt.Sprintf(`[{"id":"fr","currency":"EUR","currency_decimals":2,"selection":"all","market_ids":["fr"],"product_ids":[%d]}]`, product))
	for _, kind := range []string{"editor", "link", "revision"} {
		hash := sha256.Sum256([]byte(kind))
		fixture.Exec(`INSERT INTO preview_sessions(theme_id, token_hash, kind, expires_at, revision_id)
 SELECT theme_id, $2, $3, now()+interval '1 hour', CASE WHEN $3='editor' THEN NULL ELSE id END
 FROM theme_revisions WHERE theme_id=$1`, theme, hash[:], kind)
	}
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", PreviewDomain: "preview.test", AdminOrigin: "https://admin.test", AssetsBaseURL: "https://assets.test"}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), DB: db, Now: time.Now, SealingKey: key}
	router := withTestWorker(t, NewRouter(sc, NewModules(sc)))
	const detail = "/products/linen-studio-shirt?__merqa_template=product"
	for _, tc := range []struct {
		host, path string
		status     int
		visible    bool
	}{
		{host, detail, http.StatusNotFound, false},
		{"editor.preview.test", detail, http.StatusOK, true},
		{"editor.preview.test", "/fr" + detail, http.StatusNotFound, false},
		{"invalid.preview.test", detail, http.StatusGone, false},
		{"link.preview.test", detail, http.StatusNotFound, false},
		{"revision.preview.test", detail, http.StatusNotFound, false},
		{"editor.preview.test", "/collections/all", http.StatusOK, false},
		{"editor.preview.test", "/search?q=Linen", http.StatusOK, false},
	} {
		t.Run(tc.host+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://"+tc.host+tc.path, nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != tc.status || strings.Contains(w.Body.String(), "Linen Studio Shirt") != tc.visible {
				t.Fatalf("status %d, expected %d, draft in response %t", w.Code, tc.status, strings.Contains(w.Body.String(), "Linen Studio Shirt"))
			}
			if tc.visible && !strings.Contains(w.Body.String(), "unpriced-and-unavailable") {
				t.Fatal("draft without a price received a quote or became available")
			}
			if tc.visible && !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
				t.Fatal("draft preview was cacheable")
			}
		})
	}
}
