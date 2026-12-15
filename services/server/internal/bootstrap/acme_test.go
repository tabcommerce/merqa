package bootstrap

import (
	"context"
	"net/http/httptest"
	"testing"
)

func TestCertificateNames(t *testing.T) {
	active := true
	p := hostPolicy{store: map[string]bool{"shop.test": true}, admin: map[string]bool{"admin.test": true}, storeSuffixes: []string{".preview.test"}, custom: func(_ context.Context, name string) bool { return active && name == "extra.test" }}
	for _, name := range []string{"shop.test", "admin.test", "extra.test", "evil.test", "x.preview.test", "127.0.0.1"} {
		req := httptest.NewRequest("GET", "http://"+name+"/one?two", nil)
		w := httptest.NewRecorder()
		p.redirect(w, req)
		if want := name == "shop.test" || name == "admin.test" || name == "extra.test"; want != (w.Code == 308 && w.Header().Get("Location") == "https://"+name+"/one?two") {
			t.Fatal(name, w.Code)
		}
	}
	active = false
	if p.allowed(context.Background(), "extra.test") {
		t.Fatal("removed domain accepted")
	}
}
