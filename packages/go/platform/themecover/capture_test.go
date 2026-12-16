package themecover

import (
	"os"
	"path/filepath"
	"testing"
)

func TestChromePath(t *testing.T) {
	chrome := filepath.Join(t.TempDir(), "chromium")
	if err := os.WriteFile(chrome, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("PREVIEW_DOMAIN", "")
	t.Setenv("CLOUDFLARE_BROWSER_ACCOUNT_ID", "old")
	t.Setenv("CLOUDFLARE_BROWSER_API_TOKEN", "unused")
	for _, c := range []struct{ name, environment, origin, browser, want string }{
		{"production", "production", "https://{token}.preview.example.test", chrome, chrome},
		{"development", "development", "http://preview.localhost:9000", chrome, chrome},
		{"missing configured browser", "production", "https://preview.example.test", chrome + ".missing", ""},
		{"invalid origin", "production", "https://preview.example.test/path", chrome, ""},
		{"insecure origin", "production", "http://preview.example.test", chrome, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("PREVIEW_ORIGIN", c.origin)
			t.Setenv("THEME_SNAPSHOT_CHROME_PATH", c.browser)
			if got := ChromePath(c.environment); got != c.want {
				t.Errorf("browser %q, want %q", got, c.want)
			}
		})
	}
}
