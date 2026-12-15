package media_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	routes "tabcommerce.io/api/internal/http/routes/content"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/media"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// Both settings mutations must preserve the probe's failure code through Huma.
// Only the bucket is replaced. Authentication context, database, service and route are real.
func TestMediaProbeErrorEnvelope(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ mode, code string }{
		{"write", "media_probe_write_failed"},
		{"leak", "media_probe_private_readable"},
		{"public", "media_probe_public_unreadable"},
		{"cleanup", "media_probe_cleanup_failed"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			l := &media.Library{DB: db, Key: key}
			media.UseProbeBucket(l, tc.mode)
			r := chi.NewRouter()
			routes.NewHandler(content.New(content.Deps{DB: db, Library: l})).Register(humachi.New(r, huma.DefaultConfig("test", "1")))
			for _, action := range []string{"test", "save"} {
				req := httptest.NewRequest(http.MethodPost, "/api/v1/media-settings/"+action, strings.NewReader(`{"mode":"s3","endpoint":"https://objects.example","region":"us-east-1","bucket":"media","prefix":"","cdn_base":"","public_base":"https://cdn.example","expected_version":"00000000-0000-0000-0000-000000000000","access_key":"probe-access","secret_key":"probe-secret"}`))
				req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), store))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				var envelope platformhttp.ErrorEnvelope
				if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
					t.Fatal(err)
				}
				if w.Code != 422 || envelope.Error.Code != tc.code || envelope.Error.Message == "" || strings.Contains(w.Body.String(), "probe-secret") {
					t.Errorf("%s returned %d %s", action, w.Code, w.Body.String())
				}
			}
			var rows int
			if err := db.QueryRow(t.Context(), "SELECT count(*) FROM media_storage_settings").Scan(&rows); err != nil || rows != 0 {
				t.Fatal("failed probe persisted settings", rows, err)
			}
		})
	}
}
