package cachepolicy

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCacheHeadersByPageType(t *testing.T) {
	for _, path := range []string{"/", "/products/shirt", "/collections/all", "/de-DE/pages/help"} {
		r := httptest.NewRequest("GET", path, nil)
		w := httptest.NewRecorder()
		out := Wrap(w, r, false, nil)
		out.Header().Set("Cache-Control", "public, max-age=0, s-maxage=3600")
		out.WriteHeader(200)
		if got := w.Result().Header.Get("Cache-Control"); got != "public, max-age=0, s-maxage=3600, stale-while-revalidate=60" {
			t.Errorf("%s: %s", path, got)
		}
	}
}
func TestPrivatePagesNeverShared(t *testing.T) {
	for _, tc := range []struct {
		path, cookie string
		protected    bool
	}{
		{"/", "", true}, {"/account/orders", "", false}, {"/cart", "", false}, {"/checkout", "", false}, {"/", "market=de", false}, {"/", "session=id", false}, {"/", "cart=id", false},
	} {
		r := httptest.NewRequest(http.MethodGet, tc.path, nil)
		r.Header.Set("Cookie", tc.cookie)
		w := httptest.NewRecorder()
		out := Wrap(w, r, tc.protected, nil)
		out.Header().Set("Cache-Control", "public")
		out.Write([]byte("page"))
		if got := w.Result().Header.Get("Cache-Control"); got != "private, no-store" {
			t.Errorf("%+v: %s", tc, got)
		}
	}
}
