package forms_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	routes "tabcommerce.io/api/internal/http/routes/forms"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/forms"
	"tabcommerce.io/platform/pgtest"
)

func TestMerchantRequestsUseDefinitionAndSubmissionContracts(t *testing.T) {
	db := pgtest.Pool(t)
	router := chi.NewRouter()
	routes.NewHandler(forms.New(db)).Register(humachi.New(router, huma.DefaultConfig("Forms", "1")))
	owner := identity.WithStore(t.Context(), uuid.New(), pgtest.Store(t, db))
	call := func(ctx context.Context, method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	const base = "/api/v1/forms"
	call(t.Context(), "GET", base, "", 401)
	staff := identity.WithAccess(t.Context(), accounts.Access{StoreID: uuid.New(), UserID: uuid.New(), Role: "staff"})
	call(staff, "GET", base, "", 403)
	raw := call(owner, "POST", base, `{"title":"Contact","handle":"contact","status":"active","fields":[{"key":"message","label":"Message","type":"textarea","required":true}],"notify_emails":[],"success_message":"Thank you","idempotency_key":"create-form-1234"}`, 200)
	var form struct{ Data forms.MerchantForm }
	if err := json.Unmarshal([]byte(raw), &form); err != nil || form.Data.ID < 1 {
		t.Fatal(raw, err)
	}
	raw = call(owner, "GET", base+"?status=active&q=contact", "", 200)
	var list struct {
		Data forms.Page[forms.MerchantForm]
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil || list.Data.Total != 1 || list.Data.Items[0].Fields[0].ID != "message" {
		t.Fatal(raw, err)
	}
}
