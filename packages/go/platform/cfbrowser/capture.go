package cfbrowser

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"tabcommerce.io/platform/config"
)

// ThemeCapture is how a deployment takes the desktop previews of store themes: Cloudflare Browser
// Rendering, or a local Chrome in development. The zero value takes none. The jobs capture with it, and
// the Admin API reads it to tell a preview that is coming from one that never will.
type ThemeCapture struct {
	BaseURL, AccountID, Token string
	Chrome                    string
}

func (c ThemeCapture) Enabled() bool { return c.Token != "" || c.Chrome != "" }

// ThemeCaptureFromEnv reads CLOUDFLARE_BROWSER_ACCOUNT_ID (else CLOUDFLARE_ACCOUNT_ID) with
// CLOUDFLARE_BROWSER_API_TOKEN, or finds a Chrome in development (THEME_SNAPSHOT_CHROME_PATH names one).
// Captures use the same validated preview URLs as the editor.
func ThemeCaptureFromEnv(environment string) ThemeCapture {
	if _, err := config.ParsePreview(config.String("PREVIEW_ORIGIN", ""), config.String("PREVIEW_DOMAIN", ""), environment); err != nil {
		return ThemeCapture{}
	}
	account := cmp.Or(config.String("CLOUDFLARE_BROWSER_ACCOUNT_ID", ""), config.String("CLOUDFLARE_ACCOUNT_ID", ""))
	if token := config.String("CLOUDFLARE_BROWSER_API_TOKEN", ""); account != "" && token != "" {
		return ThemeCapture{BaseURL: config.String("CLOUDFLARE_API_URL", ""), AccountID: account, Token: token}
	}
	if environment == config.Development {
		return ThemeCapture{Chrome: findLocalChrome(config.String("THEME_SNAPSHOT_CHROME_PATH", ""))}
	}
	return ThemeCapture{}
}

// findLocalChrome returns the configured or default Chrome/Chromium executable
// on the local developer machine, or an empty string if none is installed.
func findLocalChrome(override string) string {
	candidates := []string{
		strings.TrimSpace(override),
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"google-chrome",
		"chromium",
		"chromium-browser",
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if filepath.IsAbs(c) {
			if info, err := os.Stat(c); err == nil && !info.IsDir() {
				return c
			}
			continue
		}
		if found, err := exec.LookPath(c); err == nil {
			return found
		}
	}
	return ""
}
