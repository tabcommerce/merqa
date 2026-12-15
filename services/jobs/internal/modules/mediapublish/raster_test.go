package mediapublish

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os/exec"
	"strings"
	"testing"
)

func TestRasterPublicationReencodesSupportedFormats(t *testing.T) {
	tool, err := exec.LookPath("magick")
	if err != nil {
		t.Skip("install the Jobs raster tool to exercise real image decoders")
	}
	input := rasterPNG(t, 6, 4)
	tail := []byte("<html>discard this trailing content</html>")
	for _, format := range []string{"JPEG", "PNG", "WEBP", "GIF", "AVIF"} {
		t.Run(format, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), tool, "PNG:-", format+":-")
			cmd.Stdin = bytes.NewReader(input)
			fixture, err := cmd.Output()
			if err != nil {
				t.Fatalf("encode %s fixture: %v", format, err)
			}
			raw := append(bytes.Clone(fixture), tail...)
			mime := "image/" + strings.ToLower(format)
			file, err := prepareRaster(t.Context(), tool, bytes.NewReader(raw), int64(len(raw)), sha256.Sum256(raw), mime)
			if err != nil || file.contentType != mime || file.contentDisposition != "" || bytes.Contains(file.body, tail) {
				t.Fatalf("%s was not re-encoded for inline image delivery: %v", format, err)
			}
			identify := exec.CommandContext(t.Context(), tool, "identify", "-format", "%m:%wx%h", format+":-")
			identify.Stdin = bytes.NewReader(file.body)
			if info, err := identify.Output(); err != nil || string(info) != format+":6x4" {
				t.Fatalf("re-encoded %s did not preserve its dimensions: %q, %v", format, info, err)
			}
		})
	}
	for _, test := range []struct {
		name, mime string
		data       []byte
		sha        [sha256.Size]byte
	}{
		{"spoofed image", "image/png", tail, sha256.Sum256(tail)},
		{"wrong image type", "image/jpeg", input, sha256.Sum256(input)},
		{"same length replacement", "image/png", input, sha256.Sum256(make([]byte, len(input)))},
		{"oversized dimensions", "image/png", rasterPNG(t, 8193, 1), [sha256.Size]byte{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.sha == ([sha256.Size]byte{}) {
				test.sha = sha256.Sum256(test.data)
			}
			_, err := prepareRaster(t.Context(), tool, bytes.NewReader(test.data), int64(len(test.data)), test.sha, test.mime)
			if !errors.Is(err, errInvalidMedia) {
				t.Fatalf("expected invalid media, got %v", err)
			}
		})
	}
	if err := ValidateRasterTool(tool); err != nil {
		t.Fatal(err)
	}
}

func rasterPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	img.SetNRGBA(0, 0, color.NRGBA{R: 204, G: 24, B: 48, A: 255})
	var body bytes.Buffer
	if err := png.Encode(&body, img); err != nil {
		t.Fatal(err)
	}
	return body.Bytes()
}
