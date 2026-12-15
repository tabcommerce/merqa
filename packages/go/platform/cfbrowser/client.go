// Package cfbrowser calls Cloudflare Browser Rendering's REST /screenshot endpoint
// to capture desktop theme previews and sanitizes bitmap images by decoding and
// re-encoding them so metadata and trailing bytes are stripped before storage.
package cfbrowser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	DesktopWidth   = 1280
	DesktopHeight  = 800
	MaxCoverBytes  = 4 << 20
	MaxImageSide   = 2400
	jpegQuality    = 84
	defaultBaseURL = "https://api.cloudflare.com/client/v4"
)

var (
	ErrNotConfigured = errors.New("cfbrowser: cloudflare browser rendering is not configured")
	ErrInvalidURL    = errors.New("cfbrowser: target URL must be a public HTTPS address")
	ErrInvalidImage  = errors.New("cfbrowser: image must be a valid PNG or JPEG within size limits")
	ErrUnavailable   = errors.New("cfbrowser: screenshot capture failed")

	accountPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
	hostPattern    = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// Image is a validated, re-encoded bitmap ready for object storage.
type Image struct {
	Body        []byte
	ContentType string
	Extension   string
	Width       int
	Height      int
}

// Client captures desktop screenshots via Cloudflare Browser Rendering.
type Client struct {
	HTTP      *http.Client
	BaseURL   string
	AccountID string
	Token     string
}

func (c *Client) Configured() bool {
	return c != nil && c.Token != "" && accountPattern.MatchString(strings.TrimSpace(c.AccountID))
}

// ValidatePublicHTTPS accepts only public HTTPS hostnames on the default port
// with no credentials, rejecting IP literals and loopback/local hosts.
func ValidatePublicHTTPS(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 2048 {
		return "", ErrInvalidURL
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Port() != "" {
		return "", ErrInvalidURL
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || len(host) > 253 || host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") ||
		net.ParseIP(host) != nil || !hostPattern.MatchString(host) {
		return "", ErrInvalidURL
	}
	return u.String(), nil
}

// CaptureDesktop requests a 1280x800 desktop screenshot from Cloudflare Browser
// Rendering and re-encodes the returned bitmap as a clean JPEG.
func (c *Client) CaptureDesktop(ctx context.Context, targetURL string) (Image, error) {
	if !c.Configured() {
		return Image{}, ErrNotConfigured
	}
	cleanURL, err := ValidatePublicHTTPS(targetURL)
	if err != nil {
		return Image{}, err
	}
	return c.capture(ctx, cleanURL)
}

// CaptureTrustedDesktop captures a platform-constructed preview URL (which may
// use http/localhost in local development tests when BaseURL points at a test
// fake). Production callers always construct preview URLs from PREVIEW_ORIGIN.
func (c *Client) CaptureTrustedDesktop(ctx context.Context, targetURL string) (Image, error) {
	if !c.Configured() {
		return Image{}, ErrNotConfigured
	}
	u, err := url.Parse(strings.TrimSpace(targetURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return Image{}, ErrInvalidURL
	}
	return c.capture(ctx, u.String())
}

func (c *Client) capture(ctx context.Context, targetURL string) (Image, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = defaultBaseURL
	}
	payload, err := json.Marshal(map[string]any{
		"url": targetURL,
		"viewport": map[string]int{
			"width":  DesktopWidth,
			"height": DesktopHeight,
		},
		"screenshotOptions": map[string]any{
			"type":     "jpeg",
			"quality":  jpegQuality,
			"fullPage": false,
		},
		"gotoOptions": map[string]any{
			"waitUntil": "networkidle2",
			"timeout":   25000,
		},
	})
	if err != nil {
		return Image{}, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	endpoint := base + "/accounts/" + strings.TrimSpace(c.AccountID) + "/browser-rendering/screenshot"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return Image{}, fmt.Errorf("%w: build request", ErrUnavailable)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "image/jpeg, image/png")

	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 45 * time.Second}
	}
	clientCopy := *httpClient
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := clientCopy.Do(req)
	if err != nil {
		return Image{}, fmt.Errorf("%w: request failed", ErrUnavailable)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Image{}, fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxCoverBytes+1))
	if err != nil || len(raw) == 0 || len(raw) > MaxCoverBytes {
		return Image{}, ErrInvalidImage
	}
	return ReencodeJPEG(raw)
}

// ReencodeJPEG decodes a PNG or JPEG bitmap and re-encodes it as a clean JPEG,
// stripping all EXIF metadata and trailing bytes.
func ReencodeJPEG(raw []byte) (Image, error) {
	img, w, h, _, err := decodeBounded(raw)
	if err != nil {
		return Image{}, err
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return Image{}, err
	}
	return Image{Body: out.Bytes(), ContentType: "image/jpeg", Extension: "jpg", Width: w, Height: h}, nil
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
