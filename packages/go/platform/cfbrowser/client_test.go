package cfbrowser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
)

func samplePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 32, G: 96, B: 210, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestScreenshotValidatesURLAndReencodesBitmap(t *testing.T) {
	ctx := context.Background()
	rawWithJunk := append(samplePNG(t, 1280, 800), []byte("TRAILING-METADATA-JUNK")...)

	var capturedPath, capturedAuth string
	var capturedBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedPath = r.URL.Path
		capturedAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&capturedBody); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "image/png")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rawWithJunk)
	}))
	defer server.Close()

	client := &Client{
		HTTP:      server.Client(),
		BaseURL:   server.URL,
		AccountID: "0123456789abcdef0123456789abcdef",
		Token:     "cf-test-token",
	}

	for _, bad := range []string{
		"",
		"http://demo.example.com/",
		"https://127.0.0.1/",
		"https://localhost/",
		"https://10.0.0.1/",
		"https://192.168.1.5/",
		"https://[::1]/",
		"https://user:pass@demo.example.com/",
		"https://demo.example.com:8443/",
	} {
		if _, err := client.CaptureDesktop(ctx, bad); !errors.Is(err, ErrInvalidURL) {
			t.Fatalf("expected ErrInvalidURL for %q, got %v", bad, err)
		}
	}

	img, err := client.CaptureDesktop(ctx, "https://demo.example.com/")
	if err != nil {
		t.Fatalf("CaptureDesktop: %v", err)
	}
	if capturedPath != "/accounts/0123456789abcdef0123456789abcdef/browser-rendering/screenshot" {
		t.Fatalf("unexpected path: %s", capturedPath)
	}
	if capturedAuth != "Bearer cf-test-token" {
		t.Fatalf("unexpected auth: %s", capturedAuth)
	}
	viewport, _ := capturedBody["viewport"].(map[string]any)
	if viewport["width"] != float64(DesktopWidth) || viewport["height"] != float64(DesktopHeight) {
		t.Fatalf("unexpected viewport: %#v", viewport)
	}
	if img.ContentType != "image/jpeg" || img.Extension != "jpg" {
		t.Fatalf("unexpected image type: %+v", img)
	}
	if bytes.Contains(img.Body, []byte("TRAILING-METADATA-JUNK")) {
		t.Fatalf("re-encoded image still contains trailing junk")
	}
	decoded, format, err := image.Decode(bytes.NewReader(img.Body))
	if err != nil || format != "jpeg" || decoded.Bounds().Dx() != 1280 || decoded.Bounds().Dy() != 800 {
		t.Fatalf("decoded output invalid: format=%s bounds=%v err=%v", format, decoded.Bounds(), err)
	}
}

func TestSanitizeCoverReencodesAndRejectsInvalid(t *testing.T) {
	rawWithJunk := append(samplePNG(t, 640, 400), []byte("EXIF-OR-TRAILING-BYTES")...)
	clean, err := SanitizeCover(rawWithJunk)
	if err != nil {
		t.Fatalf("SanitizeCover: %v", err)
	}
	if clean.ContentType != "image/png" || clean.Extension != "png" {
		t.Fatalf("expected png, got %+v", clean)
	}
	if bytes.Contains(clean.Body, []byte("EXIF-OR-TRAILING-BYTES")) {
		t.Fatalf("sanitized cover kept trailing bytes")
	}
	if _, err := SanitizeCover([]byte("not an image")); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("expected ErrInvalidImage, got %v", err)
	}
	if _, err := SanitizeCover(samplePNG(t, MaxImageSide+1, 10)); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("expected ErrInvalidImage for oversized dimension, got %v", err)
	}
}
