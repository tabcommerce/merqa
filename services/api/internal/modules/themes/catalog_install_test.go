package themes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/themecatalog"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/platform/pgtest"
)

func catalogTestService(t *testing.T) *Service {
	t.Helper()
	s, _ := newService(t)
	s.deps.DB = pgtest.IsolatedPool(t)
	s.deps.ContentObjects = assetstore.NewDirectoryThemeObjects(t.TempDir())
	s.deps.CatalogEnabled = true

	s.deps.DevelopmentEnabled = true
	return s
}

func seedCatalogRelease(t *testing.T, s *Service, entry uuid.UUID, handle, version, title string, files map[string][]byte) CatalogInstall {
	t.Helper()
	ctx := context.Background()
	if entry == uuid.Nil {
		if err := s.deps.DB.QueryRow(ctx, `INSERT INTO theme_catalog_entries(handle,name) VALUES($1,$2) RETURNING id`, handle, title).Scan(&entry); err != nil {
			t.Fatal(err)
		}
	}
	raw := zipTheme(t, files)
	req := CatalogInstall{OperationID: uuid.New(), ReleaseID: uuid.New()}
	if err := s.deps.DB.QueryRow(ctx, `SELECT generation+1 FROM theme_catalog_entries WHERE id=$1`, entry).Scan(&req.Generation); err != nil {
		t.Fatal(err)
	}
	item := externalapp.DirectoryTheme{ID: entry, Handle: handle, Name: title, Release: externalapp.DirectoryRelease{ID: req.ReleaseID, Sequence: req.Generation, Version: version, Package: externalapp.DirectoryFile{URL: "https://example.com/package", Size: int64(len(raw)), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}}}
	s.deps.Catalog = themecatalog.New(func(context.Context) (int64, []externalapp.DirectoryTheme, bool) {
		return req.Generation, []externalapp.DirectoryTheme{item}, true
	})
	s.deps.Catalog.HTTP.Transport = catalogZIP(raw)
	return req
}

type catalogZIP []byte

func (z catalogZIP) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(z))}, nil
}

func officialFixture(title string) map[string][]byte {
	return map[string][]byte{
		"layout/theme.liquid":         []byte("<html><head>{{ content_for_header }}</head><body>{{ content_for_layout }}</body></html>"),
		"templates/index.json":        []byte(`{"sections":{},"order":[]}`),
		"config/settings_schema.json": []byte(`[{"name":"theme_info","theme_name":"Paperlight","theme_version":"1.0.0","theme_author":"Merqa","theme_contract_version":1}]`),
		"snippets/title.liquid":       []byte(title),
	}
}

func catalogEntry(t *testing.T, s *Service, handle string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := s.deps.DB.QueryRow(context.Background(), `SELECT id FROM theme_catalog_entries WHERE handle=$1`, handle).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCatalogInstallIsolatedAndIdempotent(t *testing.T) {
	ctx := context.Background()
	s := catalogTestService(t)
	peer := catalogTestService(t)
	one, two := pgtest.Store(t, s.deps.DB), pgtest.Store(t, peer.deps.DB)

	req := seedCatalogRelease(t, s, uuid.Nil, "paperlight", "1.0", "Paperlight", officialFixture("Paperlight"))
	entry := catalogEntry(t, s, "paperlight")
	first, err := s.InstallOfficial(ctx, one, entry, req)
	if err != nil {
		t.Fatal(err)
	}
	if first.Role != "unpublished" || first.CatalogSource == nil || first.CatalogSource.ReleaseID != req.ReleaseID {
		t.Fatalf("install receipt: %+v", first)
	}
	if replay, err := s.InstallOfficial(ctx, one, entry, req); err != nil || replay.ID != first.ID || replay.RevisionID != first.RevisionID {
		t.Fatalf("install replay: %+v, %v", replay, err)
	}
	peerReq := seedCatalogRelease(t, peer, uuid.Nil, "paperlight", "1.0", "Paperlight", officialFixture("Paperlight"))
	peerReq.OperationID = req.OperationID
	second, err := peer.InstallOfficial(ctx, two, catalogEntry(t, peer, "paperlight"), peerReq)
	if err != nil || second.ID == first.ID {
		t.Fatalf("second store install: %+v, %v", second, err)
	}
	for i := 1; i < MaxThemesPerStore-1; i++ {
		if _, err := s.Copy(ctx, one, first.ID, fmt.Sprintf("Draft %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	results := make(chan error, 2)
	for range 2 {
		go func() {
			attempt := req
			attempt.OperationID = uuid.New()
			_, err := s.InstallOfficial(ctx, one, entry, attempt)
			results <- err
		}()
	}
	x, y := <-results, <-results
	if !((x == nil && errors.Is(y, ErrLibraryFull)) || (y == nil && errors.Is(x, ErrLibraryFull))) {
		t.Fatalf("last slot outcomes: %v, %v", x, y)
	}
}

func TestRestoreStarterWhileAnotherThemeIsLive(t *testing.T) {
	ctx := t.Context()
	s := catalogTestService(t)
	store := pgtest.Store(t, s.deps.DB)
	base, err := s.InstallStarter(ctx, store, "Renamed")
	if err != nil {
		t.Fatal(err)
	}
	copy, err := s.Copy(ctx, store, base.ID, "My theme")
	if err != nil {
		t.Fatal(err)
	}
	req := seedCatalogRelease(t, s, uuid.Nil, "paperlight", "1.0", "Base", officialFixture("Paperlight"))
	other, err := s.InstallOfficial(ctx, store, catalogEntry(t, s, "paperlight"), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := publishReviewed(t, s, ctx, store, other.ID, &base.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, store, base.ID); err != nil {
		t.Fatal(err)
	}
	if offer, err := s.StarterOffer(ctx); err != nil || offer != nil {
		t.Fatal(offer, err)
	}
	if err := s.Delete(ctx, store, copy.ID); err != nil {
		t.Fatal(err)
	}
	if offer, err := s.StarterOffer(ctx); err != nil || offer == nil || offer.Name != "Base" {
		t.Fatal(offer, err)
	}
	added, err := s.AddStarter(ctx, store, "")
	if err != nil || added.ID == base.ID || added.Role != "unpublished" || added.CatalogSource != nil || added.StarterVersion == "" {
		t.Fatal(added, err)
	}
	if live, _, err := s.Get(ctx, store, other.ID); err != nil || live.Role != "main" {
		t.Fatal(live, err)
	}
	if offer, err := s.StarterOffer(ctx); err != nil || offer != nil {
		t.Fatal(offer, err)
	}
}
