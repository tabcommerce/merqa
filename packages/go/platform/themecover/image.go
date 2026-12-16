// Package themecover locates the local screenshot browser and sanitizes
// theme screenshots and uploaded cover images before storage.
package themecover

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
)

const (
	DesktopWidth  = 1280
	DesktopHeight = 800
	MaxCoverBytes = 4 << 20
	MaxImageSide  = 2400
	jpegQuality   = 84
)

var (
	ErrNotConfigured = errors.New("themecover: browser not configured")
	ErrInvalidURL    = errors.New("themecover: invalid preview URL")
	ErrInvalidImage  = errors.New("themecover: invalid or oversized cover image")
)

// Image is a validated, re-encoded bitmap ready for object storage.
type Image struct {
	Body        []byte
	ContentType string
	Extension   string
	Width       int
	Height      int
}

// DesktopJPEG rejects blank or incorrectly sized captures and emits a clean JPEG,
// stripping all EXIF metadata and trailing bytes.
func DesktopJPEG(raw []byte) (Image, error) {
	img, w, h, _, err := decodeBounded(raw)
	if err != nil || w != DesktopWidth || h != DesktopHeight || uniform(img) {
		return Image{}, ErrInvalidImage
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return Image{}, err
	}
	return Image{Body: out.Bytes(), ContentType: "image/jpeg", Extension: "jpg", Width: w, Height: h}, nil
}

// A browser may successfully write a single-colour frame before the theme paints.
func uniform(img image.Image) bool {
	first := img.At(0, 0)
	for y := 0; y < DesktopHeight; y++ {
		for x := 0; x < DesktopWidth; x++ {
			if img.At(x, y) != first {
				return false
			}
		}
	}
	return true
}

// SanitizeCover decodes a PNG or JPEG cover upload and re-encodes it in its
// canonical format so metadata and trailing junk are never published.
func SanitizeCover(raw []byte) (Image, error) {
	img, w, h, format, err := decodeBounded(raw)
	if err != nil {
		return Image{}, err
	}
	var out bytes.Buffer
	switch format {
	case "png":
		if err := png.Encode(&out, img); err != nil {
			return Image{}, err
		}
		return Image{Body: out.Bytes(), ContentType: "image/png", Extension: "png", Width: w, Height: h}, nil
	case "jpeg":
		if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
			return Image{}, err
		}
		return Image{Body: out.Bytes(), ContentType: "image/jpeg", Extension: "jpg", Width: w, Height: h}, nil
	default:
		return Image{}, ErrInvalidImage
	}
}

func decodeBounded(raw []byte) (image.Image, int, int, string, error) {
	if len(raw) == 0 || len(raw) > MaxCoverBytes {
		return nil, 0, 0, "", ErrInvalidImage
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "png" && format != "jpeg") ||
		cfg.Width < 1 || cfg.Height < 1 || cfg.Width > MaxImageSide || cfg.Height > MaxImageSide {
		return nil, 0, 0, "", ErrInvalidImage
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, "", ErrInvalidImage
	}
	return img, cfg.Width, cfg.Height, format, nil
}
