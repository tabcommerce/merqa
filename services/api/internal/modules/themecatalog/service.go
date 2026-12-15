// Package themecatalog adapts the verified directory to the merchant library.
package themecatalog

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/platform/publichttp"
	"tabcommerce.io/platform/schemaversion"
)

var (
	ErrUnavailable = errors.New("the official theme catalog is unavailable")
	ErrUpgrade     = errors.New("upgrade the engine before installing this theme")
	ErrDownload    = errors.New("the theme package could not be downloaded or verified")
)

type Service struct {
	directory func(context.Context) (int64, []externalapp.DirectoryTheme, bool)
	HTTP      *http.Client
}

func New(directory func(context.Context) (int64, []externalapp.DirectoryTheme, bool)) *Service {
	client := publichttp.NewProbe(publichttp.ProbeOptions{})
	client.Timeout = time.Minute
	return &Service{directory: directory, HTTP: client}
}

type ThemeCatalogListing struct {
	ID              uuid.UUID `json:"id"`
	Handle          string    `json:"handle"`
	Name            string    `json:"name"`
	Description     string    `json:"description"`
	ImageURL        string    `json:"image_url"`
	DemoURL         string    `json:"demo_url"`
	Generation      int64     `json:"generation"`
	ReleaseID       uuid.UUID `json:"release_id"`
	Version         string    `json:"version"`
	Notes           string    `json:"notes"`
	RequiresUpgrade bool      `json:"requires_upgrade"`
}

type Entry struct {
	ThemeCatalogListing
	Sequence int64
	Package  externalapp.DirectoryFile
	Cover    externalapp.DirectoryFile
}

func label(labels map[string]string, locale string) string {
	if v := labels[locale]; v != "" {
		return v
	}
	if base, _, ok := strings.Cut(locale, "-"); ok && labels[base] != "" {
		return labels[base]
	}
	if v, ok := labels["en"]; ok || len(labels) == 0 {
		return v
	}
	return labels[slices.Sorted(maps.Keys(labels))[0]]
}

func (s *Service) Entries(ctx context.Context, locale string) ([]Entry, error) {
	if s == nil {
		return nil, ErrUnavailable
	}
	generation, items, ok := s.directory(ctx)
	if !ok {
		return nil, ErrUnavailable
	}
	out := make([]Entry, 0, len(items))
	for _, item := range items {
		r := item.Release
		var imageURL string
		if item.Cover.URL != "" {
			imageURL = "/api/v1/theme-catalog/" + item.ID.String() + "/cover/" + item.Cover.SHA256
		}
		out = append(out, Entry{ThemeCatalogListing: ThemeCatalogListing{
			ID: item.ID, Handle: item.Handle, Name: item.Name, Description: label(item.Description, locale), DemoURL: item.DemoURL, ImageURL: imageURL, Generation: generation,
			ReleaseID: r.ID, Version: r.Version, Notes: label(r.Notes, locale), RequiresUpgrade: r.MinSchema > schemaversion.Head,
		}, Sequence: r.Sequence, Package: r.Package, Cover: item.Cover})
	}
	return out, nil
}

// Download uses only signed metadata. Never forward the merchant request.
// Discard dst on error. Only a verified download returns its SHA-256.
func (s *Service) Download(ctx context.Context, file externalapp.DirectoryFile, dst io.Writer) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, file.URL, nil)
	if err != nil || file.Size <= 0 || file.Size > 64<<20 {
		return nil, ErrDownload
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return nil, ErrDownload
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ErrDownload
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(resp.Body, file.Size+1))
	digest := hash.Sum(nil)
	if err != nil || n != file.Size || fmt.Sprintf("%x", digest) != file.SHA256 {
		return nil, ErrDownload
	}
	return digest, nil
}
