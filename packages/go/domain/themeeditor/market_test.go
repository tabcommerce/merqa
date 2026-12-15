package themeeditor_test

import (
	"errors"
	"testing"

	"tabcommerce.io/domain/themeeditor"
	"tabcommerce.io/themeproto"
)

var marketFiles = map[string][]byte{
	"config/markets.json":                   []byte(`{"markets":{"ca":{"parent":"@default"}}}`),
	"templates/index.context.ca.json":       []byte(`{"context":{"market":"ca"},"parent":"index.json","sections":{"x":{"settings":{"t":"Eh"}}},"order":["x"]}`),
	"sections/header-group.context.ca.json": []byte(`{"context":{"market":"ca"},"parent":"header-group.json","sections":{}}`),
	"config/settings_data.context.ca.json":  []byte(`{"context":{"market":"ca"},"current":{"accent":"#f00"}}`),
}

func TestContextKeepsMarketFilesOutOfLists(t *testing.T) {
	files := editorFiles()
	for p, body := range marketFiles {
		files[p] = body
	}
	ctx, err := themeeditor.ContextFromReader(workerContext(t), themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: files}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range ctx.Templates {
		if tpl.Name == "index.context.ca" {
			t.Fatalf("context file listed as template: %+v", tpl)
		}
	}
	for _, g := range ctx.SectionGroups {
		if g.Name == "header-group.context.ca" {
			t.Fatalf("context file listed as section group: %+v", g)
		}
	}
	documents := map[string]bool{}
	for _, d := range ctx.Documents {
		documents[d.Path] = true
	}
	for p := range marketFiles {
		if !documents[p] || !themeeditor.IsDocument(p) {
			t.Errorf("%s is not an editor document", p)
		}
	}
}

func TestOverlayAcceptsMarketFiles(t *testing.T) {
	overlay := map[string]string{}
	for p, body := range marketFiles {
		overlay[p] = string(body)
	}
	if err := themeeditor.ValidateOverlay(overlay); err != nil {
		t.Fatalf("market files refused: %v", err)
	}
	for p, body := range map[string]string{
		"config/markets.json":                  `{"markets":{"ca":{"parent":"ca"}}}`,
		"templates/index.context.ca.json":      `[]`,
		"config/settings_data.context.ca.json": `nope`,
	} {
		var issues *themeeditor.OverlayError
		if err := themeeditor.ValidateOverlay(map[string]string{p: body}); !errors.As(err, &issues) {
			t.Errorf("%s accepted %s", p, body)
		}
	}
}
