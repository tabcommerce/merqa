package commerce

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/commerce"
	"tabcommerce.io/platform/pgtest"
)

func TestCommerceAuthorizedLifecycle(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	audits := 0
	svc := module.New(module.Deps{DB: db, Record: func(_ context.Context, _ audit.Actor, w audit.Write, _ error) {
		audits++
		if w.Request != nil {
			t.Error("configuration body entered audit")
		}
	}})
	r := chi.NewRouter()
	api := humachi.New(r, huma.DefaultConfig("test", "1"))
	NewHandler(svc).Register(api)
	for _, tc := range []struct {
		method, path, body string
		auth               bool
		status             int
	}{
		{"GET", "/api/v1/commerce/general", "", false, 401},
		{"GET", "/api/v1/commerce/general", "", true, 200},
		{"GET", "/api/v1/commerce/storefront", "", true, 200},
		{"GET", "/api/v1/commerce/privacy", "", true, 200},
		{"PUT", "/api/v1/commerce/storefront", `{"expected_version":"v1","idempotency_key":"preferences-intent-123","values":{"homepage_title":"Home"}}`, true, 409},
		{"GET", "/api/v1/commerce/unknown", "", true, 422},
		{"PUT", "/api/v1/commerce/general", `{"expected_version":"v1","idempotency_key":"commerce-intent-123","values":{"name":"Store"}}`, true, 409},
		{"PUT", "/api/v1/commerce/general", `{"expected_version":"v1","idempotency_key":"x","values":{}}`, true, 422},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		if tc.auth {
			req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), store))
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if tc.path == "/api/v1/commerce/privacy" && (strings.Count(w.Body.String(), `"default_value":`) != 2) {
			t.Errorf("privacy response dropped the localized default: %s", w.Body.String())
		}
		if w.Code != tc.status {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	if audits != 2 {
		t.Fatalf(" audits=%d", audits)
	}
}

// The brand group reaches Bridge like any group, and image previews pass through (commerce-settings.md "Brand").
func TestBrandImageReadsNativePreview(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	var id int64
	if err := db.QueryRow(t.Context(), `INSERT INTO commerce.media_files(url,mime_type) VALUES('/media/logo.png','image/png') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	svc := module.New(module.Deps{DB: db, Record: func(context.Context, audit.Actor, audit.Write, error) {}})
	snap, err := svc.Get(t.Context(), store, "brand")
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	NewHandler(svc).Register(humachi.New(r, huma.DefaultConfig("test", "1")))
	raw, _ := json.Marshal(CommerceMutation{Key: uuid.NewString(), Version: snap.Version, Values: map[string]string{"logo": strconv.FormatInt(id, 10)}})
	for _, method := range []string{"PUT", "GET"} {
		req := httptest.NewRequest(method, "/api/v1/commerce/brand", strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req.WithContext(identity.WithStore(req.Context(), uuid.New(), store)))
		if w.Code != 200 || strings.Count(w.Body.String(), `"preview_url":"/media/logo.png"`) != 1 {
			t.Fatalf("%s %d: %s", method, w.Code, w.Body.String())
		}
	}
}
