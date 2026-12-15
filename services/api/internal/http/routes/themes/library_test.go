package themes

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/themes"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/pgtest"
)

// A store imports one theme ZIP at a time: each import may hold its archive
// and decompressed files in memory, so a second concurrent import of the
// same store is refused instead of multiplying that.
func TestThemeImportOneAtATimePerStore(t *testing.T) {
	pool := pgtest.IsolatedPool(t)
	h := NewHandler(themes.New(themes.Deps{DevelopmentEnabled: true, DB: pool}))
	store := pgtest.Store(t, pool)
	_, release, err := h.themes.AdmitUpload(t.Context(), store)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for range 2 {
		if code, read := importOnce(h, store); code != http.StatusTooManyRequests || read {
			t.Fatalf("same store busy: status %d, body read %v", code, read)
		}
	}
}

type watchedBody struct{ read bool }

func (b *watchedBody) Read(p []byte) (int, error) {
	b.read = true
	return 0, io.EOF
}

// importOnce posts an import whose body records whether anything read it.
func importOnce(h *Handler, store uuid.UUID) (int, bool) {
	return importWithin(h, store, 250*time.Millisecond)
}
func importWithin(h *Handler, store uuid.UUID, timeout time.Duration) (int, bool) {
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(identity.WithStore(r.Context(), uuid.New(), store)))
		})
	})
	h.registerImport(humachi.New(router, huma.DefaultConfig("test", "1")))
	body := &watchedBody{}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/themes/import", body)
	r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	r = r.WithContext(ctx)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w.Code, body.read
}

func TestImportRefusedBeforeBodyRead(t *testing.T) {
	disabled := NewHandler(themes.New(themes.Deps{}))
	if code, read := importOnce(disabled, uuid.New()); code != http.StatusServiceUnavailable || read {
		t.Fatalf("development off: status %d, body read %v", code, read)
	}
	pool := pgtest.IsolatedPool(t)
	enabled := NewHandler(themes.New(themes.Deps{DevelopmentEnabled: true, DB: pool}))
	{
		_, release, err := enabled.themes.AdmitUpload(t.Context(), pgtest.Store(t, pool))
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	if code, read := importOnce(enabled, pgtest.Store(t, pool)); code < 400 || read {
		t.Fatalf("wait canceled: status %d, body read %v", code, read)
	}
}

// The CLI HTTP client has a 15-second total request deadline and the API
// bounds request reads at 15 seconds. Return a structured refusal before either.
func TestWaitingImportReturnsBusyBeforeBodyRead(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	h := NewHandler(themes.New(themes.Deps{DevelopmentEnabled: true, DB: db}))
	{
		_, release, err := h.themes.AdmitUpload(t.Context(), pgtest.Store(t, db))
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	if code, read := importWithin(h, pgtest.Store(t, db), 7*time.Second); code != http.StatusTooManyRequests || read {
		t.Fatalf("waiting import: status %d, body read %v", code, read)
	}
}

func TestExpiredUploadWorkReturnsStorageUnavailable(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	s := themes.New(themes.Deps{DevelopmentEnabled: true, DB: db})
	store := pgtest.Store(t, db)
	ctx, cancel := context.WithTimeoutCause(t.Context(), 0, themes.ErrUploadWorkTimeout)
	defer cancel()
	_, importErr := s.ImportZIP(ctx, store, uuid.New(), "Import", []byte("zip"))
	_, commitErr := s.CommitUpload(ctx, store, uuid.New())
	for _, err := range []error{importErr, commitErr} {
		out, ok := MapError(err).(*platformhttp.HumaErrorEnvelope)
		if !ok || out.GetStatus() != 503 || out.ErrorBody.Code != "theme_storage_unavailable" {
			t.Fatalf("processing deadline: %v", err)
		}
	}
}
