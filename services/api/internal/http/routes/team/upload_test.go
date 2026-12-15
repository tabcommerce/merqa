package team

import (
	"net/http/httptest"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/routes/content"
	"tabcommerce.io/api/internal/http/routes/resources"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/platform/membudget"
)

type unreadBody struct{ t *testing.T }

func (b unreadBody) Read([]byte) (int, error) {
	b.t.Fatal("read an unauthorized or rate-limited body")
	return 0, nil
}

func TestUploadPermissionsPrecedeReceipt(t *testing.T) {
	b := membudget.New(256<<20, 2)
	membudget.Install(b)
	defer membudget.Install(nil)
	for range 8 {
		done, err := b.Receive()
		if err != nil {
			t.Fatal(err)
		}
		defer done()
	}
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(nil).BeforeRegister(api)
	content.NewHandler(nil).Register(api)
	resources.NewHandler(nil).Register(api)
	for _, path := range []string{"/api/v1/files", "/api/v1/media"} {
		for _, tc := range []struct {
			role string
			code int
		}{{"", 401}, {"staff", 403}, {"owner", 429}} {
			req := httptest.NewRequest("POST", path, unreadBody{t})
			req.Header.Set("Content-Type", "multipart/form-data; boundary=slow")
			if tc.role != "" {
				req = req.WithContext(identity.WithAccess(req.Context(), accounts.Access{StoreID: uuid.New(), UserID: uuid.New(), Role: tc.role}))
			}
			out := httptest.NewRecorder()
			router.ServeHTTP(out, req)
			if out.Code != tc.code || tc.code == 429 && out.Header().Get("Retry-After") != "1" {
				t.Errorf("%s %q: %d %s", path, tc.role, out.Code, out.Body.String())
			}
		}
	}
}
