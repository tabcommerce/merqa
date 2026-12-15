package stores

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func exportRouter(t *testing.T, h *Handler, store uuid.UUID) *chi.Mux {
	t.Helper()
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(identity.WithStore(r.Context(), uuid.New(), store)))
		})
	})
	h.registerExport(humachi.New(router, huma.DefaultConfig("test", "1")))
	return router
}

func TestStoreExportStreamsZip(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	ts := themes.New(themes.Deps{DB: pool, Assets: assetstore.Dir{Root: filepath.Join(t.TempDir(), "assets")}})
	if _, err := ts.InstallStarter(ctx, store, ""); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(module.New(module.Deps{DB: pool, PrepareThemeExport: func(ctx context.Context, id uuid.UUID) (module.ThemeArchive, error) { return ts.PrepareExport(ctx, id) }}))
	w := httptest.NewRecorder()
	exportRouter(t, h, store).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/store/export", nil))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("status %d, type %q: %s", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	outer, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]*zip.File{}
	for _, f := range outer.File {
		names[f.Name] = f
	}
	inner := names["themes.zip"]
	if names["store.json"] == nil || inner == nil {
		t.Fatalf("entries: %v", names)
	}
	if inner.Method != zip.Store {
		t.Fatal("themes.zip was compressed a second time")
	}
	r, err := inner.Open()
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(r)
	r.Close()
	if err != nil {
		t.Fatal(err)
	}
	if z, err := zip.NewReader(bytes.NewReader(body), int64(len(body))); err != nil || len(z.File) == 0 {
		t.Fatalf("inner archive: %v", err)
	}
}

func TestStoreExportAdmission(t *testing.T) {
	prepared := 0
	h := NewHandler(module.New(module.Deps{PrepareThemeExport: func(context.Context, uuid.UUID) (module.ThemeArchive, error) {
		prepared++
		return nil, nil
	}}))
	busy := uuid.New()
	h.exporting.Store(busy, struct{}{})
	w := httptest.NewRecorder()
	exportRouter(t, h, busy).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/store/export", nil))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("same store twice: %d", w.Code)
	}
	for range cap(h.exports) {
		h.exports <- struct{}{}
	}
	w = httptest.NewRecorder()
	exportRouter(t, h, uuid.New()).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/store/export", nil))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("every slot taken: %d", w.Code)
	}
	if prepared != 0 {
		t.Fatal("a refused export built its archive")
	}
}

type failingArchive struct{}

func (failingArchive) WriteTo(_ context.Context, w io.Writer) error {
	if _, err := w.Write(bytes.Repeat([]byte("x"), 64<<10)); err != nil {
		return err
	}
	return errors.New("theme body vanished")
}

func TestStoreExportWithMissingThemeFileIsRefused(t *testing.T) {
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	h := NewHandler(module.New(module.Deps{DB: pool, PrepareThemeExport: func(context.Context, uuid.UUID) (module.ThemeArchive, error) {
		return nil, themes.ErrExportIncomplete
	}}))
	w := httptest.NewRecorder()
	exportRouter(t, h, store).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/store/export", nil))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "export_incomplete") {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

func TestStoreExportFailingMidStreamAbortsTheResponse(t *testing.T) {
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	var logged bytes.Buffer
	h := NewHandler(module.New(module.Deps{DB: pool, PrepareThemeExport: func(context.Context, uuid.UUID) (module.ThemeArchive, error) {
		return failingArchive{}, nil
	}})).WithLogger(slog.New(slog.NewTextHandler(&logged, nil)))
	router := chi.NewRouter()
	router.Use(chimiddleware.Recoverer)
	router.Mount("/", exportRouter(t, h, store))
	server := httptest.NewServer(router)
	defer server.Close()
	res, err := http.Get(server.URL + "/api/v1/store/export")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if _, err := io.ReadAll(res.Body); err == nil {
		t.Fatal("a cut-short archive downloaded as a complete body")
	}
	if !strings.Contains(logged.String(), "theme body vanished") {
		t.Fatalf("write failure not logged: %q", logged.String())
	}
	if _, busy := h.exporting.Load(store); busy {
		t.Fatal("an aborted export kept its slot")
	}
}
