package bootstrap

import (
	"bytes"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/pgtest"
)

// Every developer read validates its own body: Huma names body schemas by Go
// type name, and the fonts lookup once shared the resources lookup's schema
// (its families body was rejected as "expected refs"). Without a grant each
// well-formed request reaches authorization, never a 422.
func TestDeveloperBodiesValidateAgainstTheirOwnSchema(t *testing.T) {
	sc := &svc.ServiceContext{DB: pgtest.Pool(t), Config: svc.Config{PreviewOrigin: "https://{token}.preview.test"}, Logger: slog.Default()}
	sc.Now = time.Now
	m := NewModules(sc)
	r := chi.NewRouter()
	r.Use(identity.Middleware(m.Accounts.Resolve, false))
	api := openapi.NewAPI(r, "development", slog.Default())
	NewRegistry(sc, m).Register(api)
	// Parameters of an embedded unexported struct are not read: the CLI's
	// font search once ignored its query. The search takes all three.
	var params []string
	for _, p := range api.OpenAPI().Paths["/api/v1/developer/fonts"].Get.Parameters {
		params = append(params, p.Name)
	}
	if got := strings.Join(params, ","); got != "Authorization,q,category,cursor" {
		t.Errorf("developer font search parameters: %s", got)
	}
	for path, body := range map[string]string{
		"/api/v1/developer/fonts/lookup":     `{"families":["inter"]}`,
		"/api/v1/developer/fonts/faces":      `{"families":["inter"]}`,
		"/api/v1/developer/resources/lookup": `{"refs":[{"kind":"image","id":"1"}]}`,
	} {
		req := httptest.NewRequest("POST", path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 401 || !strings.Contains(w.Body.String(), "device_unauthorized") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
}
