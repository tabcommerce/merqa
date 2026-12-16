package themesnapshots

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"tabcommerce.io/platform/themecover"
)

// Set THEME_SNAPSHOT_CHROME_PATH to opt into the end-to-end browser check.
func TestLocalChromeDesktop(t *testing.T) {
	binary := os.Getenv("THEME_SNAPSHOT_CHROME_PATH")
	if binary == "" {
		t.Skip("local Chromium not requested")
	}
	var escaped atomic.Bool
	untrusted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		escaped.Store(true)
	}))
	defer untrusted.Close()
	assets := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		_, _ = w.Write([]byte("body{margin:0;background:linear-gradient(to right,red 50%,blue 50%)}"))
	}))
	defer assets.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<link rel="stylesheet" href="%s/assets/theme.css"><img src="%s/other">`, assets.URL, untrusted.URL)
	}))
	defer server.Close()
	capturer := &LocalChromeCapturer{Binary: binary, AssetsBaseURL: assets.URL + "/assets"}
	img, err := capturer.CaptureTrustedDesktop(context.Background(), server.URL+"/__preview/test/")
	if escaped.Load() {
		t.Fatal("capture contacted an unrelated origin")
	}
	if err != nil {
		t.Fatal(err)
	}
	shot, err := jpeg.Decode(bytes.NewReader(img.Body))
	if err != nil {
		t.Fatal(err)
	}
	r, _, _, _ := shot.At(100, 100).RGBA()
	_, _, b, _ := shot.At(1100, 100).RGBA()
	_, g, _, _ := shot.At(100, 100).RGBA()
	if img.Width != themecover.DesktopWidth || img.Height != themecover.DesktopHeight || r < 60000 || b < 60000 || g > 5000 {
		t.Errorf("unexpected preview %dx%d (%d,%d,%d)", img.Width, img.Height, r, g, b)
	}
}
