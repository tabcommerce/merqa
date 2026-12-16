package themecover

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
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
	img.Set(0, 0, color.White)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDesktopJPEGStripsTrailingData(t *testing.T) {
	rawWithJunk := append(samplePNG(t, 1280, 800), []byte("TRAILING-METADATA-JUNK")...)
	img, err := DesktopJPEG(rawWithJunk)
	if err != nil {
		t.Fatal(err)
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

func TestDesktopJPEGRejectsEmptyFrames(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1280, 800))); err != nil {
		t.Fatal(err)
	}
	for _, frame := range [][]byte{buf.Bytes(), samplePNG(t, 10, 10)} {
		if _, err := DesktopJPEG(frame); !errors.Is(err, ErrInvalidImage) {
			t.Fatalf("accepted invalid frame: %v", err)
		}
	}
}
