package team

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
)

func TestExternalAppOperationsRequireOwnerBeforeHandler(t *testing.T) {
	for _, op := range []string{"browseExternalAppDirectory", "getExternalAppDirectoryIcon", "lookupExternalApp", "previewExternalAppAuthorization", "decideExternalAppAuthorization", "listExternalApps", "getExternalApp", "reduceExternalAppScopes", "uninstallExternalApp"} {
		r := chi.NewRouter()
		api := humachi.New(r, huma.DefaultConfig("test", "1"))
		NewHandler(nil).BeforeRegister(api)
		calls := 0
		huma.Register(api, huma.Operation{Method: "POST", Path: "/test", OperationID: op}, func(context.Context, *struct{}) (*struct{}, error) { calls++; return nil, nil })
		for _, role := range []string{"staff", "owner"} {
			req := httptest.NewRequest("POST", "/test", nil)
			req = req.WithContext(identity.WithAccess(req.Context(), accounts.Access{StoreID: uuid.New(), UserID: uuid.New(), Role: role, Permissions: []string{"integrations.manage", "settings.manage", "external_apps.authorize"}}))
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if role == "staff" && (w.Code != 403 || !strings.Contains(w.Body.String(), "owner_required") || calls != 0) {
				t.Errorf("%s reached handler or wrong error: %d %s", op, w.Code, w.Body.String())
			}
			if role == "owner" && calls != 1 {
				t.Errorf("%s denied owner", op)
			}
		}
	}
}
