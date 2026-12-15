package editor

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/rendertest"
	"tabcommerce.io/themeproto/settings"
	"tabcommerce.io/themeproto/values"
)

func TestEditorOverlayIsValidatedAndRenderedByTheWorker(t *testing.T) {
	s, store, id := previewFixture(t)
	s.deps.MarketOverrides = true
	ctx := client.WithExecutor(t.Context(), rendertest.New(t).Run)
	open := func() PreviewSession {
		p, err := s.CreatePreviewSession(ctx, store, id, "editor")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first, peer := open(), open()
	const index = "templates/index.json"
	files := map[string]string{
		index:                             `{"sections":{"hero":{"type":"hero","blocks":{"title":{"type":"heading","settings":{"heading":"UnsavedTitle"}}},"block_order":["title"]}},"order":["hero"]}`,
		"config/markets.json":             `{"markets":{"ca":{"parent":"@default"}}}`,
		"templates/index.context.ca.json": `{"context":{"market":"ca"},"parent":"index.json","sections":{"hero":{"blocks":{"title":{"settings":{"heading":"CanadianPreview"}}}}}}`,
	}
	if _, err := s.UpdateOverlay(ctx, store, first.ID, 1, files); err != nil {
		t.Fatal(err)
	}
	var invalid *OverlayError
	if _, err := s.UpdateOverlay(ctx, store, first.ID, 2, map[string]string{index: `{"sections":{"x":{"type":"nonexistent-section"}},"order":["x"]}`}); !errors.As(err, &invalid) {
		t.Fatalf("unknown section accepted: %v", err)
	}
	_, docs, err := s.deps.Documents(ctx, store, id)
	if err != nil {
		t.Fatal(err)
	}
	saved := map[string][]byte{}
	for _, d := range docs {
		saved[d.Path] = d.Content
	}
	live := themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: saved}
	read := func(p PreviewSession) themeproto.Reader {
		row, err := sqlc.New(s.deps.DB).GetPreviewSession(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		var edits map[string]string
		if err = json.Unmarshal(row.Overlay, &edits); err != nil {
			t.Fatal(err)
		}
		overlay := map[string][]byte{}
		for path, body := range edits {
			overlay[path] = []byte(body)
		}
		return themeproto.OverlayReader{Base: live, Files: overlay}
	}
	preview := read(first)
	for _, tc := range []struct {
		reader themeproto.Reader
		title  string
	}{
		{preview, "UnsavedTitle"}, {settings.MarketReader(preview, []string{"ca"}), "CanadianPreview"},
		{live, ""}, {settings.MarketReader(read(peer), []string{"ca"}), ""},
	} {
		html, err := client.RenderPage(ctx, tc.reader, "index", values.Bindings{})
		if err != nil {
			t.Fatal(err)
		}
		for _, title := range []string{"UnsavedTitle", "CanadianPreview"} {
			if strings.Contains(string(html), title) != (tc.title == title) {
				t.Fatalf("expected %q, wrong visibility of %q", tc.title, title)
			}
		}
	}
}

func TestSchemasMemoizedOnlyForTheSavedSnapshot(t *testing.T) {
	s, store, id := previewFixture(t)
	pool := rendertest.New(t)
	calls := 0
	ctx := client.WithExecutor(t.Context(), func(ctx context.Context, tenant string, build func() ([]byte, error)) ([]byte, error) {
		calls++
		return pool.Run(ctx, tenant, build)
	})
	for _, locale := range []string{"", "fr"} {
		if _, err := s.Context(ctx, store, id, locale); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("same snapshot: %d calls", calls)
	}
	_, docs, err := s.deps.Documents(ctx, store, id)
	if err != nil {
		t.Fatal(err)
	}
	docs = append(docs, themes.Document{Path: "sections/new.liquid", Content: []byte(`{% schema %}{"name":"New"}{% endschema %}`)})
	schemas, err := client.Schemas(ctx, s.reader(docs))
	if err != nil || calls != 2 || len(schemas["sections/new.liquid"].JSON) == 0 {
		t.Fatalf("new snapshot: %d calls, %v", calls, err)
	}
}
