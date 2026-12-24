package bootstrap

import (
	"net/http/httptest"
	"strings"
	"testing"

	platformhttp "tabcommerce.io/platform/http"
)

func TestExtensionScriptPolicy(t *testing.T) {
	const base = "https://cdn.example.org/extension/v1"
	const theme = "/assets/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/theme.js"
	for _, tc := range []struct {
		name            string
		canvas, sandbox bool
		status          int
		sources         []string
		want            bool
	}{
		{"live", false, false, 200, []string{base, base + "/"}, true},
		{"missing", false, false, 404, []string{base}, true},
		{"canvas", true, false, 200, []string{base}, false},
		{"sandbox", false, true, 200, []string{base}, false},
		{"error", false, false, 500, []string{base}, false},
		{"invalid", false, false, 200, []string{"https://cdn.example.org", "https://cdn.example.org/", "https://cdn.example.org//", base + "/../", base + "/%2e%2e/", base + "/%2F", base + "?x", base + "#frag", base + ";script-src", base + ",", base + " *", base + "\\", "https://*.example.org/v/", "https://user@cdn.example.org/v/", "http://cdn.example.org/v/", "https://cdn.example.org:8888/v/", "/v/", "https://cdn.example.org/v//x/"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := &storeWriter{ResponseWriter: rec, s: newSingleOrigin(testShop), canvas: tc.canvas, sandbox: tc.sandbox}
			ctx := platformhttp.WithScriptSources(t.Context(), &w.sources)
			platformhttp.SetScriptSources(ctx, []string{theme, base}, tc.sources)
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(tc.status)
			var policy string
			for _, v := range rec.Header().Values("Content-Security-Policy") {
				if strings.HasPrefix(v, "script-src ") {
					policy = v
				}
			}
			want := newSingleOrigin(testShop).storeScripts([]string{theme}, nil)
			if tc.want {
				want = strings.Replace(want, "script-src ", "script-src "+base+"/ ", 1)
			}
			if policy != want {
				t.Fatalf("got %q, want %q", policy, want)
			}
		})
	}
}
func TestExtensionSourceBudget(t *testing.T) {
	var sources []string
	for i := 0; i < 32; i++ {
		sources = append(sources, "https://cdn.example.org/"+strings.Repeat("a", 500)+string(rune('A'+i))+"/")
	}
	got := newSingleOrigin(testShop).storeScripts(nil, sources)
	if len(got)-len(newSingleOrigin(testShop).storeScripts(nil, nil)) > 4096 || !strings.Contains(got, sources[0]) || !strings.HasSuffix(got, "worker-src "+testShop+"/__merqa/challenge/worker.js") {
		t.Fatal("unbounded or truncated policy")
	}
}

func TestExtensionSourcesStayOffPlatformShells(t *testing.T) {
	for _, policy := range []string{"default-src 'none'; script-src 'self';", "default-src 'none'; script-src 'self' https://js.stripe.com https://*.js.stripe.com;"} {
		rec := httptest.NewRecorder()
		w := &storeWriter{ResponseWriter: rec, s: newSingleOrigin(testShop)}
		w.sources.ExtensionAssets = []string{"https://cdn.example.org/app/"}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Security-Policy", policy)
		w.WriteHeader(200)
		if strings.Contains(strings.Join(rec.Header().Values("Content-Security-Policy"), " "), "cdn.example.org") {
			t.Fatal("platform shell allowed extensions")
		}
	}
}
