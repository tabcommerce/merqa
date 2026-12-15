package externalapps

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
)

func TestDirectoryRoutesRequireOwner(t *testing.T) {
	f := fixture(t)
	for _, suffix := range []string{"", "/icons/" + strings.Repeat("a", 64)} {
		success := 200
		if suffix != "" {
			success = 404
		}
		for user, want := range map[uuid.UUID]int{uuid.Nil: 401, uuid.New(): 403, f.owner: success} {
			r := httptest.NewRequest("GET", "/api/v1/external-apps/directory"+suffix, nil)
			if user != uuid.Nil {
				r = r.WithContext(identity.WithStore(r.Context(), user, f.store))
			}
			w := httptest.NewRecorder()
			f.router.ServeHTTP(w, r)
			if w.Code != want {
				t.Errorf("%s want %d got %d %s", suffix, want, w.Code, w.Body.String())
			}
			if want == 200 && (!strings.Contains(w.Body.String(), `"available":false`) || !strings.Contains(w.Body.String(), `"entries":[]`) || w.Header().Get("Cache-Control") != "private, no-store") {
				t.Error(w.Body.String())
			}
		}
	}
}

func TestDirectoryIconResponse(t *testing.T) {
	w := httptest.NewRecorder()
	ctx := humatest.NewContext(nil, httptest.NewRequest("GET", "/", nil), w)
	iconResponse([]byte("image")).Body(ctx)
	if w.Code != 200 || w.Body.String() != "image" || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal(w)
	}
}
