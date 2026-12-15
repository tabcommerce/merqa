package cfbrowser

import (
	"os"
	"path/filepath"
	"testing"
)

func TestThemeCaptureFromEnv(t *testing.T) {
	chrome := filepath.Join(t.TempDir(), "chrome")
	if err := os.WriteFile(chrome, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	// No Chrome of the host's own.
	t.Setenv("PATH", t.TempDir())
	preview := "https://{token}.preview.example.test"
	for _, c := range []struct {
		name, environment                       string
		origin, account, shared, token, browser string
		want                                    ThemeCapture
	}{
		{name: "nothing configured", environment: "production", origin: preview},
		{name: "cloudflare", environment: "production", origin: preview, account: "a", shared: "b", token: "t", want: ThemeCapture{AccountID: "a", Token: "t"}},
		{name: "cloudflare through the shared account", environment: "production", origin: preview, shared: "b", token: "t", want: ThemeCapture{AccountID: "b", Token: "t"}},
		{name: "a token without an account", environment: "production", origin: preview, token: "t"},
		{name: "fixed preview", environment: "production", origin: "https://preview.example.test", account: "a", token: "t", want: ThemeCapture{AccountID: "a", Token: "t"}},
		{name: "invalid origin", environment: "production", origin: "https://preview.test/path", account: "a", token: "t"},
		{name: "a local Chrome in development", environment: "development", origin: preview, browser: chrome, want: ThemeCapture{Chrome: chrome}},
		{name: "no local Chrome in production", environment: "production", origin: preview, browser: chrome},
	} {
		t.Run(c.name, func(t *testing.T) {
			for k, v := range map[string]string{"PREVIEW_ORIGIN": c.origin, "CLOUDFLARE_BROWSER_ACCOUNT_ID": c.account, "CLOUDFLARE_ACCOUNT_ID": c.shared, "CLOUDFLARE_BROWSER_API_TOKEN": c.token, "THEME_SNAPSHOT_CHROME_PATH": c.browser, "CLOUDFLARE_API_URL": ""} {
				t.Setenv(k, v)
			}
			if got := ThemeCaptureFromEnv(c.environment); got != c.want || got.Enabled() != (c.want != ThemeCapture{}) {
				t.Fatalf("%+v, want %+v", got, c.want)
			}
		})
	}
}
