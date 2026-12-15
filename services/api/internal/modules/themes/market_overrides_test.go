package themes

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/starter"
)

// marketChanges customizes the starter's home page and accent for market ca.
var marketChanges = map[string]string{
	"config/markets.json":                  `{"markets":{"ca":{"parent":"@default"}}}`,
	"templates/index.context.ca.json":      `{"context":{"market":"ca"},"parent":"index.json","sections":{}}`,
	"config/settings_data.context.ca.json": `{"context":{"market":"ca"},"current":{}}`,
}

func marketSave() []Change {
	var out []Change
	for p, body := range marketChanges {
		out = append(out, Change{Path: p, Content: []byte(body)})
	}
	return out
}

func TestMarketFilesGatedOnEveryWritePath(t *testing.T) {
	ctx := context.Background()
	s, db := newService(t)
	s.deps.DevelopmentEnabled = true
	store := pgtest.Store(t, db)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Save(ctx, store, th.ID, marketSave()); !errors.Is(err, ErrMarketOverridesUnavailable) {
		t.Fatalf("editor save without the edition: %v", err)
	}
	if after, _, err := s.Documents(ctx, store, th.ID); err != nil || after.Version != th.Version {
		t.Fatalf("a refused save changed the theme: %v %v", after.Version, err)
	}
	entry, err := themedev.Describe("config/markets.json", []byte(marketChanges["config/markets.json"]))
	if err != nil {
		t.Fatal(err)
	}
	files := []themedev.Entry{entry}
	digest, _ := themedev.Digest(files)
	if _, err := s.PrepareUpload(ctx, store, PrepareUpload{OperationID: uuid.New(), UnpublishedName: "Push", Digest: digest, Files: files, Runtime: themedev.LocalRuntime()}); !errors.Is(err, ErrMarketOverridesUnavailable) {
		t.Fatalf("CLI upload (and code save) without the edition: %v", err)
	}
	base, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	for p, body := range marketChanges {
		base[p] = []byte(body)
	}
	if _, err := s.ImportZIP(ctx, store, uuid.New(), "Imported", zipTheme(t, base)); !errors.Is(err, ErrMarketOverridesUnavailable) {
		t.Fatalf("ZIP import without the edition: %v", err)
	}

	s.deps.MarketOverrides = true
	if _, _, err := s.Save(ctx, store, th.ID, marketSave()); err != nil {
		t.Fatalf("editor save with the edition: %v", err)
	}
	if got := doc(t, s, store, th.ID, "templates/index.context.ca.json"); string(got.Content) != marketChanges["templates/index.context.ca.json"] {
		t.Fatalf("saved context file = %q", got.Content)
	}
	// A save that leaves a market file invalid is refused like any theme error.
	bad := []Change{{Path: "templates/index.context.eu.json", Content: []byte(`{"context":{"market":"eu"},"parent":"index.json","sections":{}}`)}}
	var invalid *InvalidError
	if _, _, err := s.Save(ctx, store, th.ID, bad); !errors.As(err, &invalid) {
		t.Fatalf("unlisted market saved: %v", err)
	}
}

func TestExportImportCarriesMarketFiles(t *testing.T) {
	ctx := context.Background()
	s, db := newService(t)
	s.deps.DevelopmentEnabled, s.deps.MarketOverrides = true, true
	store := pgtest.Store(t, db)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Save(ctx, store, th.ID, marketSave()); err != nil {
		t.Fatal(err)
	}
	data, err := s.Export(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	exported := map[string][]byte{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(r)
		r.Close()
		exported[f.Name] = body
	}
	for p, body := range marketChanges {
		if got := exported[th.ID.String()+"/"+p]; string(got) != body {
			t.Fatalf("export of %s = %q", p, got)
		}
	}
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	for p, body := range marketChanges {
		files[p] = []byte(body)
	}
	imported, err := s.ImportZIP(ctx, store, uuid.New(), "Imported", zipTheme(t, files))
	if err != nil {
		t.Fatal(err)
	}
	for p, body := range marketChanges {
		if got := doc(t, s, store, imported.ID, p); string(got.Content) != body {
			t.Fatalf("import of %s = %q", p, got.Content)
		}
	}
}
