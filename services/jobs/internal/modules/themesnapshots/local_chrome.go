package themesnapshots

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"tabcommerce.io/platform/config"
	"tabcommerce.io/platform/themecover"
)

// LocalChromeCapturer renders only preview URLs created by the worker.
type LocalChromeCapturer struct {
	Binary        string
	AssetsBaseURL string
}

func (c *LocalChromeCapturer) CaptureTrustedDesktop(ctx context.Context, rawURL string) (themecover.Image, error) {
	if c.Binary == "" {
		return themecover.Image{}, themecover.ErrNotConfigured
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return themecover.Image{}, themecover.ErrInvalidURL
	}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "merqa-theme-snap-*")
	if err != nil {
		return themecover.Image{}, err
	}
	defer os.RemoveAll(dir)
	outFile := filepath.Join(dir, "desktop.png")

	// Disable implicit loopback access. Only the preview and the configured
	// theme asset origin may load directly, including on different ports.
	bypass := "<-loopback>;" + chromeOrigin(u)
	if assets, err := url.Parse(c.AssetsBaseURL); err == nil && assets.User == nil && assets.Host != "" {
		// Validate the authority before appending to Chrome's rule list.
		if _, err := config.ParsePreview(assets.Scheme+"://"+assets.Host, "", ""); err == nil {
			bypass += ";" + chromeOrigin(assets)
		}
	}
	cmd := exec.CommandContext(runCtx, c.Binary,
		"--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check",
		"--password-store=basic", "--use-mock-keychain", "--disable-background-networking", "--disable-extensions", "--hide-scrollbars",
		"--user-data-dir="+filepath.Join(dir, "profile"),
		"--proxy-server=http://127.0.0.1:1",
		"--proxy-bypass-list="+bypass,
		fmt.Sprintf("--window-size=%d,%d", themecover.DesktopWidth, themecover.DesktopHeight),
		"--virtual-time-budget=4000", "--screenshot="+outFile, rawURL,
	)
	// Neither pass service credentials to Chrome nor log the session URL.
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "PATH=" + os.Getenv("PATH")}
	if err := cmd.Run(); err != nil {
		return themecover.Image{}, fmt.Errorf("chromium screenshot: %w", err)
	}
	file, err := os.Open(outFile)
	if err != nil {
		return themecover.Image{}, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, themecover.MaxCoverBytes+1))
	if err != nil {
		return themecover.Image{}, err
	}
	return themecover.DesktopJPEG(raw)
}

// An omitted port in a Chromium bypass rule matches every port.
func chromeOrigin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return u.Scheme + "://" + u.Hostname() + ":" + port
}
