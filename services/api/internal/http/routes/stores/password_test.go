package stores

import (
	"bytes"
	"context"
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
	module "tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/platform/pgtest"
)

func TestStorefrontPasswordSubscriptionRoute(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		paused bool
		saas   bool
		want   int
		code   string
	}{
		{"unsubscribed SaaS", false, true, http.StatusPaymentRequired, "subscription_required"},
		{"store paused for billing", true, false, http.StatusPaymentRequired, "subscription_required"},
		// A store opens on its own data: no site connection and no admission scan stand in the way.
		{"OSS store with no site connection", false, false, http.StatusOK, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := pgtest.IsolatedPool(t)
			store := pgtest.Store(t, db)
			user := uuid.New()
			if _, err := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'Owner','fixture')`, user, user.String()+"@example.test"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, `UPDATE stores SET password_enabled=true,billing_paused=$1 WHERE singleton`, tc.paused); err != nil {
				t.Fatal(err)
			}
			service := module.New(module.Deps{DB: db, IncludeServicePauses: tc.saas})
			before, err := service.Password(ctx, store)
			if err != nil || !before.Enabled {
				t.Fatalf("initial password enabled = %v, %v", before.Enabled, err)
			}
			router := chi.NewRouter()
			NewHandler(service).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
			body, err := json.Marshal(map[string]any{"enabled": false, "acknowledged_order_email_reason": "no_provider", "password": before.Password, "message": "Updated", "expected_version": before.Version})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPut, "/api/v1/store/password", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req.WithContext(identity.WithStore(ctx, user, store)))
			if rec.Code != tc.want {
				t.Fatalf("disable password got %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
			after, err := service.Password(ctx, store)
			if err != nil {
				t.Fatal(err)
			}
			if tc.code != "" && (!strings.Contains(rec.Body.String(), `"`+tc.code+`"`) || !after.Enabled || after.Version != before.Version || after.Message != before.Message) {
				t.Fatalf("refusal changed settings or lost the error code: %+v, %s", after, rec.Body.String())
			}
			if tc.want == http.StatusOK && (after.Enabled || after.Version == before.Version) {
				t.Fatalf("OSS did not open or rotate its token: %+v", after)
			}
		})
	}
}
