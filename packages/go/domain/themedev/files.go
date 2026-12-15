// Package themedev defines the shared theme development file contract.
package themedev

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"tabcommerce.io/themeproto"
)

type Kind string

const (
	Document            Kind = "document"
	Asset               Kind = "asset"
	Development         Kind = "development"
	MaxBytes                 = 64 << 20
	MaxDevelopmentBytes      = 64 << 10
)

var portableSegment = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)
var reservedSegment = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|COM[0-9]|LPT[0-9])(?:\.|$)`)
var assetTypes = map[string]string{".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".json": "application/json", ".txt": "text/plain; charset=utf-8", ".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif", ".ico": "image/x-icon", ".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf", ".mp4": "video/mp4", ".webm": "video/webm"}

// Classify rejects nonportable paths; it never cleans or decodes them.
func Classify(p string) (Kind, error) {
	if len(p) == 0 || len(p) > 200 || path.Clean(p) != p || strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("invalid relative path")
	}
	for _, part := range strings.Split(p, "/") {
		if !portableSegment.MatchString(part) || strings.HasSuffix(part, ".") || reservedSegment.MatchString(part) {
			return "", fmt.Errorf("nonportable path segment")
		}
	}
	if p == "AGENTS.md" || p == "DESIGN.md" || strings.HasPrefix(p, "docs/theme-development/") && strings.HasSuffix(p, ".md") {
		return Development, nil
	}
	if err := themeproto.ValidatePath(p); err != nil {
		return "", err
	}
	if themeproto.IsAsset(p) {
		if _, ok := assetTypes[path.Ext(p)]; !ok {
			return "", fmt.Errorf("unsupported asset type")
		}
		return Asset, nil
	}
	return Document, nil
}
func MIME(p string) string { return assetTypes[path.Ext(p)] }
func Limit(k Kind) int64 {
	switch k {
	case Asset:
		return themeproto.MaxAssetBytes
	case Development:
		return MaxDevelopmentBytes
	default:
		return themeproto.MaxFileBytes
	}
}

type Entry struct {
	Path   string `json:"path"`
	Kind   Kind   `json:"kind"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

func Describe(p string, b []byte) (Entry, error) {
	k, err := Classify(p)
	if err != nil {
		return Entry{}, err
	}
	if int64(len(b)) > Limit(k) {
		return Entry{}, fmt.Errorf("file exceeds %d bytes", Limit(k))
	}
	sum := sha256.Sum256(b)
	return Entry{Path: p, Kind: k, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(b))}, nil
}

// Digest validates the whole manifest before computing its canonical identity.
func Digest(entries []Entry) (string, error) {
	if len(entries) > themeproto.MaxFiles {
		return "", fmt.Errorf("too many files")
	}
	sorted := slices.Clone(entries)
	slices.SortFunc(sorted, func(a, b Entry) int { return strings.Compare(a.Path, b.Path) })
	seen := map[string]bool{}
	h := sha256.New()
	var total int64
	for _, e := range sorted {
		k, err := Classify(e.Path)
		if err != nil || k != e.Kind {
			return "", fmt.Errorf("invalid manifest path %q", e.Path)
		}
		key := strings.ToLower(e.Path)
		if seen[key] {
			return "", fmt.Errorf("case-colliding path %q", e.Path)
		}
		seen[key] = true
		sum, err := hex.DecodeString(e.SHA256)
		if err != nil || len(sum) != 32 || strings.ToLower(e.SHA256) != e.SHA256 {
			return "", fmt.Errorf("invalid sha256")
		}
		if e.Size < 0 || e.Size > Limit(k) {
			return "", fmt.Errorf("invalid size")
		}
		total += e.Size
		if total > MaxBytes {
			return "", fmt.Errorf("theme exceeds %d bytes", MaxBytes)
		}
		h.Write([]byte(e.Path))
		h.Write([]byte{0})
		h.Write(sum)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
