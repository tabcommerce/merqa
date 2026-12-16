package themecover

import (
	"os/exec"

	"tabcommerce.io/platform/config"
)

// ChromePath is shared by the API and Jobs so a missing browser is reported
// as unavailable instead of leaving the Admin polling for a screenshot.
func ChromePath(environment string) string {
	if _, err := config.ParsePreview(config.String("PREVIEW_ORIGIN", ""), config.String("PREVIEW_DOMAIN", ""), environment); err != nil {
		return ""
	}
	candidates := []string{
		"chromium-headless-shell", "chromium", "chromium-browser", "google-chrome",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
	}
	if path := config.String("THEME_SNAPSHOT_CHROME_PATH", ""); path != "" {
		candidates = []string{path}
	}
	for _, name := range candidates {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}
