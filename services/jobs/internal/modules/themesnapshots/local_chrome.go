package themesnapshots

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"tabcommerce.io/platform/cfbrowser"
)

// LocalChromeCapturer is a development-only desktop screenshot capturer for
// local *.preview.localhost storefronts that Cloudflare Browser Rendering
// cannot reach. Production and staging always use cfbrowser.Client.
type LocalChromeCapturer struct {
	Binary  string
	Timeout time.Duration
}

func (c *LocalChromeCapturer) CaptureTrustedDesktop(ctx context.Context, rawURL string) (cfbrowser.Image, error) {
	if strings.TrimSpace(c.Binary) == "" {
		return cfbrowser.Image{}, fmt.Errorf("local chrome binary not configured")
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return cfbrowser.Image{}, fmt.Errorf("invalid local preview url")
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	tmpDir, err := os.MkdirTemp("", "pw-theme-snap-*")
	if err != nil {
		return cfbrowser.Image{}, err
	}
	defer os.RemoveAll(tmpDir)
	outFile := filepath.Join(tmpDir, "desktop.png")

	cmd := exec.CommandContext(
		runCtx,
		c.Binary,
		"--headless=new",
		"--disable-gpu",
		"--no-first-run",
		"--no-default-browser-check",
		"--hide-scrollbars",
		"--window-size=1280,800",
		"--virtual-time-budget=4000",
		"--screenshot="+outFile,
		u.String(),
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		return cfbrowser.Image{}, fmt.Errorf("local chrome screenshot failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		return cfbrowser.Image{}, err
	}
	return cfbrowser.ReencodeJPEG(raw)
}
