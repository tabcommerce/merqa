package bootstrap

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/svc"
)

// Exercise the real origin router: an Edge no-store header must not mask a
// cacheable origin response when a merchant changes a URL or object handle.
func TestStorefrontRedirectHTTPNoStore(t *testing.T) {
	db := pgtest.Pool(t)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	host := uuid.NewString() + ".test"
	store, _ := seedStore(t, db, host, "Demo")
	seedManualRedirect(t, db, store, "/pages/guide/old", "/pages/guide/renamed")
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", PreviewDomain: "preview.test", AdminOrigin: "https://admin.test"}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), DB: db, Now: time.Now, SealingKey: key}
	modules := NewModules(sc)

	router := withTestWorker(t, NewRouter(sc, modules))
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		t.Run(method, func(t *testing.T) {
			req := httptest.NewRequest(method, "http://"+host+"/pages/guide/old?q=safe+value&sort_by=name", nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/pages/guide/renamed?q=safe+value&sort_by=name" {
				t.Fatalf("redirect: %d %v %s", rec.Code, rec.Header(), rec.Body.String())
			}
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("origin redirect cache policy = %q, want no-store", rec.Header().Get("Cache-Control"))
			}
		})
	}
}

func seedManualRedirect(t *testing.T, db *pgxpool.Pool, store uuid.UUID, path, target string) {
	t.Helper()
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.storefront_redirect_versions(source_id,revision,last_id) VALUES($1,1,1)`, store); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.storefront_redirects(source_id,id,source_path,target,kind,resource_id) VALUES($1,1,$2,$3,'manual',0)`, store, path, target); err != nil {
		t.Fatal(err)
	}
}
