package commerce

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
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/commerce"
	"tabcommerce.io/platform/pgtest"
)

// The store's checkout field arrangement (checkout-layout.md "Field editor and visibility"):
// read and saved in PostgreSQL, validated first, private, audited without the ids.
func TestCheckoutFieldsRoutes(t *testing.T) {
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	var audits []audit.Write
	svc := module.New(module.Deps{DB: pool, Record: func(_ context.Context, _ audit.Actor, w audit.Write, _ error) { audits = append(audits, w) }})
	r := chi.NewRouter()
	NewHandler(svc).Register(humachi.New(r, huma.DefaultConfig("test", "1")))
	do := func(method, body string, auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/checkout-fields", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if auth {
			req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), store))
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	if w := do("GET", "", false); w.Code != 401 {
		t.Fatalf("unauthenticated read: %d", w.Code)
	}
	get := do("GET", "", true)
	if get.Code != 200 || get.Header().Get("Cache-Control") != "private, no-store" || !strings.Contains(get.Body.String(), `"order":[]`) || !strings.Contains(get.Body.String(), `"hidden":[]`) {
		t.Fatalf("read: %d %v %s", get.Code, get.Header(), get.Body.String())
	}
	save := do("PUT", `{"order":["x/gift","retired/field"],"hidden":["x/gift"]}`, true)
	if save.Code != 200 || !strings.Contains(save.Body.String(), `"hidden":["x/gift"]`) {
		t.Fatalf("save: %d %s", save.Code, save.Body.String())
	}
	if read := do("GET", "", true); !strings.Contains(read.Body.String(), `"order":["x/gift","retired/field"]`) {
		t.Fatalf("persisted layout: %s", read.Body.String())
	}
	if len(audits) != 1 || audits[0].Action != "commerce.checkout_fields" || strings.Contains(func() string { b, _ := json.Marshal(audits[0]); return string(b) }(), "x/gift") {
		t.Fatalf("audit: %+v", audits)
	}

	ids := make([]string, 41)
	for i := range ids {
		ids[i] = `"x/` + strings.Repeat("a", i+1) + `"`
	}
	for name, body := range map[string]string{
		"too many":  `{"order":[` + strings.Join(ids, ",") + `],"hidden":[]}`,
		"empty id":  `{"order":[""],"hidden":[]}`,
		"long id":   `{"order":["` + strings.Repeat("x", 201) + `"],"hidden":[]}`,
		"duplicate": `{"order":["a/b","a/b"],"hidden":[]}`,
		"not list":  `{"order":"a/b","hidden":[]}`,
	} {
		if w := do("PUT", body, true); w.Code != 422 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	if read := do("GET", "", true); read.Body.String() != save.Body.String() {
		t.Fatalf("invalid layout changed stored fields: %s", read.Body.String())
	}
}
