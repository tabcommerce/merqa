package themecatalog_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/editor"
	"tabcommerce.io/api/internal/modules/themecatalog"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/schemaversion"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSignedCatalogInstallAndUpdate(t *testing.T) {
	ctx := t.Context()
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	root := t.TempDir()
	body := fixtureZIP(t, "Maison")
	file := func() externalapp.DirectoryFile {
		return externalapp.DirectoryFile{URL: "https://example.com/package", SHA256: fmt.Sprintf("%x", sha256.Sum256(body)), Size: int64(len(body))}
	}
	entry := externalapp.DirectoryTheme{ID: uuid.New(), Handle: "maison", Name: "Maison", Description: map[string]string{"en": "Design"}, Release: externalapp.DirectoryRelease{ID: uuid.New(), Version: "1.0", Sequence: 2, MinSchema: schemaversion.Head + 1, Package: file()}}
	entry.Cover = externalapp.DirectoryFile{URL: "https://example.com/image", Size: 128, SHA256: fmt.Sprintf("%x", sha256.Sum256(body)), MediaType: "image/png"}
	available := true
	generation := int64(10)
	items := []externalapp.DirectoryTheme{entry}
	d := themecatalog.New(func(context.Context) (int64, []externalapp.DirectoryTheme, bool) { return generation, items, available })
	calls := 0
	d.HTTP.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.URL.String() != entry.Release.Package.URL || r.Header.Get("Authorization")+r.Header.Get("Cookie") != "" {
			t.Fatalf("unexpected request %v", r)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})
	s := themes.New(themes.Deps{DB: db, Assets: assetstore.Dir{Root: filepath.Join(root, "public")}, ContentObjects: assetstore.NewDirectoryThemeObjects(filepath.Join(root, "private")), CatalogEnabled: true, Catalog: d})
	list, err := s.CatalogListings(ctx, store, uuid.Nil, "en")
	if err != nil || len(list) != 1 || !list[0].RequiresUpgrade || list[0].Description != "Design" || list[0].Generation != generation {
		t.Fatal(list, err)
	}
	req := themes.CatalogInstall{ReleaseID: entry.Release.ID, Generation: generation, OperationID: uuid.New()}
	install := func() (themes.ThemeImport, error) { return s.InstallOfficial(ctx, store, entry.ID, req) }
	if _, err := install(); !errors.Is(err, themecatalog.ErrUpgrade) {
		t.Fatal(err)
	}
	items[0].Release.MinSchema = schemaversion.Head
	req.Generation--
	if _, err := install(); !errors.Is(err, themes.ErrCatalogChanged) || calls != 0 {
		t.Fatal(err, calls)
	}
	req.Generation++
	good := body
	for _, bad := range [][]byte{good[:len(good)-1], append(bytes.Clone(good), 0), make([]byte, len(good))} {
		body = bad
		if _, err := install(); !errors.Is(err, themecatalog.ErrDownload) {
			t.Fatal(err)
		}
	}
	body = []byte("invalid zip")
	items[0].Release.Package = file()
	if _, err := install(); !errors.Is(err, themes.ErrUploadInvalid) {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM theme_catalog_entries").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	body = good
	items[0].Release.Package = file()
	first, err := install()
	if err != nil || first.Role != "unpublished" || first.CatalogSource == nil || first.CatalogSource.EntryID != entry.ID || first.CatalogSource.ReleaseID != req.ReleaseID {
		t.Fatal(first, err)
	}
	// Even a new signed generation cannot replace the bytes of a known version.
	generation++
	saved := req
	req.Generation = generation
	req.OperationID = uuid.New()
	body = fixtureZIP(t, "tampered version")
	items[0].Release.Package = file()
	if _, err := install(); !errors.Is(err, themes.ErrCatalogChanged) {
		t.Fatal(err)
	}
	req = saved
	before := calls
	available = false
	if replay, err := install(); err != nil || replay.ID != first.ID || calls != before {
		t.Fatal(replay, err, calls)
	}
	req.OperationID = uuid.New()
	if _, err := install(); !errors.Is(err, themes.ErrCatalogUnavailable) {
		t.Fatal(err)
	}
	available = true
	generation++
	body = fixtureZIP(t, "New")
	items[0].Release = externalapp.DirectoryRelease{ID: uuid.New(), Version: "2.0", Sequence: 3, Package: file()}
	if _, err := db.Exec(ctx, "UPDATE theme_catalog_entries SET image_url=$1 WHERE id=$2", entry.Cover.URL, entry.ID); err != nil {
		t.Fatal(err)
	}
	wantCover := "/api/v1/theme-catalog/" + entry.ID.String() + "/cover/" + entry.Cover.SHA256
	detail, _, err := s.Get(ctx, store, first.ID)
	if err != nil || detail.CatalogSource == nil || detail.CatalogSource.ImageURL != wantCover {
		t.Errorf("installed detail: %+v %v", detail.CatalogSource, err)
	}
	local, err := s.List(ctx, store)
	if err != nil || len(local) != 1 || local[0].UpdateVersion != "" || local[0].CatalogSource.ImageURL == entry.Cover.URL {
		t.Fatal(local, err)
	}
	library, err := s.Library(ctx, store)
	if err != nil || len(library) != 1 || library[0].CatalogSource.ImageURL != wantCover || library[0].UpdateVersion != "2.0" || calls != before {
		t.Fatal(library, err, calls)
	}
	next := items[0].Release.ID
	if _, err := s.UpdateToRelease(ctx, store, first.ID, uuid.New(), "en"); !errors.Is(err, themes.ErrCatalogChanged) || calls != before {
		t.Fatal(err, calls)
	}
	report, err := s.UpdateToRelease(ctx, store, first.ID, next, "de")
	if err != nil || report.Theme.Name != "Aktualisierte Kopie von Maison" || report.Theme.ID == first.ID || report.Theme.CatalogSource.ReleaseID != next || calls != before+1 {
		t.Fatal(report, err, calls)
	}
	items = nil
	if _, err := install(); !errors.Is(err, themes.ErrCatalogChanged) {
		t.Fatal(err)
	}
	library, err = s.Library(ctx, store)
	if err != nil || len(library) != 2 || library[0].UpdateVersion != "" || library[1].UpdateVersion != "" || library[0].CatalogSource.ImageURL != "" || library[1].CatalogSource.ImageURL != "" {
		t.Fatal(library, err)
	}
}

func fixtureZIP(t *testing.T, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, item := range [][2]string{
		{"layout/theme.liquid", "<html><head>{{ content_for_header }}</head><body>{{ content_for_layout }}</body></html>"},
		{"templates/index.json", `{"sections":{},"order":[]}`},
		{"config/settings_schema.json", `[{"name":"theme_info","theme_name":"Fixture","theme_version":"1.0.0","theme_author":"Merqa","theme_contract_version":1}]`},
		{"snippets/title.liquid", "<h1>" + text + "</h1>"},
		{"assets/style.css", "body {color: red}"},
	} {
		f, err := w.Create(item[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(item[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDownloadRejectsRedirect(t *testing.T) {
	d := themecatalog.New(nil)
	calls := 0
	d.HTTP.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://elsewhere.example.com/zip"}}, Body: http.NoBody}, nil
	})
	if _, err := d.Download(t.Context(), externalapp.DirectoryFile{URL: "https://example.com/package", Size: 123}, io.Discard); !errors.Is(err, themecatalog.ErrDownload) || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestDirectoryLanguageFallback(t *testing.T) {
	item := externalapp.DirectoryTheme{
		Description: map[string]string{"en": "Design", "fr": "Conception", "fr-CA": "Création", "zh-CN": "设计"},
		Release:     externalapp.DirectoryRelease{Notes: map[string]string{"de": "Neu", "zh-CN": "新版"}},
	}
	directory := themecatalog.New(func(context.Context) (int64, []externalapp.DirectoryTheme, bool) {
		return 1, []externalapp.DirectoryTheme{item}, true
	})
	for _, tc := range []struct{ locale, description, notes string }{
		{"zh-CN", "设计", "新版"},
		{"fr-CA", "Création", "Neu"},
		{"fr-FR", "Conception", "Neu"},
		{"es", "Design", "Neu"},
	} {
		entries, err := directory.Entries(t.Context(), tc.locale)
		if err != nil || len(entries) != 1 || entries[0].Description != tc.description || entries[0].Notes != tc.notes {
			t.Errorf("%s: %v %v", tc.locale, entries, err)
		}
	}
}

func TestDatabaseCatalogLifecycle(t *testing.T) {
	ctx := t.Context()
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	entry := uuid.New()
	var body, envelope []byte
	release := func(seq int, title string) uuid.UUID {
		body = fixtureZIP(t, title)
		id := uuid.New()
		now := time.Now().UTC()
		payload := []byte(fmt.Sprintf(`{"version":1,"sequence":%d,"issued_at":%q,"expires_at":%q,"entries":[],"revoked":[],"themes":[{"id":%q,"name":"Maison","handle":"maison","release":{"id":%q,"sequence":%d,"version":"%d.0","min_schema":1,"package":{"url":"https://example.com/package","size":%d,"sha256":"%x"}}}]}`, seq, now.Add(-time.Minute).Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339), entry, id, seq, seq, len(body), sha256.Sum256(body)))
		enc := base64.RawURLEncoding.EncodeToString
		envelope, err = json.Marshal(map[string]any{"payload": enc(payload), "signatures": []map[string]string{{"key_id": "test", "alg": "ed25519", "sig": enc(ed25519.Sign(key, payload))}}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	d := themecatalog.New(func(ctx context.Context) (int64, []externalapp.DirectoryTheme, bool) {
		dir, err := externalapp.VerifyDirectory(ctx, envelope, map[string]ed25519.PublicKey{"test": pub}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return dir.Sequence, dir.Themes, true
	})
	d.HTTP.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})
	s := themes.New(themes.Deps{DB: db, Assets: assetstore.Dir{Root: t.TempDir()}, CatalogEnabled: true, Catalog: d})
	base, err := s.InstallStarter(ctx, store, "Base")
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.InstallOfficial(ctx, store, entry, themes.CatalogInstall{OperationID: uuid.New(), ReleaseID: release(1, "First"), Generation: 1})
	if err != nil {
		t.Fatal(err)
	}
	var documents, objects int
	err = db.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM theme_catalog_release_files f JOIN theme_blobs b USING (sha256) WHERE f.release_id=$1),
 (SELECT count(*) FROM theme_content_objects)`, first.CatalogSource.ReleaseID).Scan(&documents, &objects)
	if err != nil || documents != 4 || objects != 0 {
		t.Fatalf("release documents=%d objects=%d err=%v", documents, objects, err)
	}
	ed := editor.New(editor.Deps{DB: db, Documents: s.Documents, PreviewOrigin: "https://{token}.preview.example", Now: time.Now})
	if _, err := ed.CreatePreviewSession(ctx, store, first.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PreviewRefs(ctx, store, first.ID, first.RevisionID); err != nil {
		t.Fatal(err)
	}
	publish := func(id, revision uuid.UUID) {
		t.Helper()
		review, err := s.PublicationReview(ctx, store, id, revision)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.PublishRevision(ctx, store, id, review.Request(uuid.New(), true)); err != nil {
			t.Fatal(err)
		}
	}
	publish(first.ID, first.RevisionID)
	next, err := s.UpdateToRelease(ctx, store, first.ID, release(2, "Second"), "en")
	if err != nil {
		t.Fatal(err)
	}
	dup, err := s.Copy(ctx, store, next.Theme.ID, "Edited")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.Save(ctx, store, dup.ID, []themes.Change{{Path: "snippets/title.liquid", ExpectedSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("<h1>Second</h1>"))), Content: []byte("Edited")}}); err != nil {
		t.Fatal(err)
	}
	if err = s.ExportTo(ctx, store, io.Discard); err != nil {
		t.Fatal(err)
	}
	publish(base.ID, uuid.Nil)
	for _, id := range []uuid.UUID{dup.ID, next.Theme.ID, first.ID} {
		if err := s.Delete(ctx, store, id); err != nil {
			t.Fatal(err)
		}
	}
}
