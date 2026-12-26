package samplestore

import (
	"encoding/json"
	"testing"

	"tabcommerce.io/starter"
)

// Base's footer holds two menus, and the sample store may fill both: the shop links and customer care.
func TestThemeEditsBindFooterMenus(t *testing.T) {
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	i := &importer{bindRefs: true, ids: map[string]int64{"menu:main-menu": 7, "menu:footer": 8, "menu:customer-care": 9}}
	i.Menus = []menu{{Slug: "main-menu"}, {Slug: "footer"}, {Slug: "customer-care"}}
	edits, err := i.themeEdits()
	if err != nil {
		t.Fatal(err)
	}
	if len(edits) != 2 {
		t.Fatalf("edits for %d files, want the header and the footer", len(edits))
	}
	menuID := func(file string, path ...string) string {
		t.Helper()
		doc, err := edits[file](files[file])
		if err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		var node any
		if err := json.Unmarshal(body, &node); err != nil {
			t.Fatal(err)
		}
		for _, key := range append(path, "settings", "menu", "id") {
			m, _ := node.(map[string]any)
			node = m[key]
		}
		id, _ := node.(string)
		return id
	}
	if got := menuID("sections/header-group.json", "sections", "header"); got != "7" {
		t.Errorf("header menu %q, want 7", got)
	}
	if got := menuID("sections/footer-group.json", "sections", "footer", "blocks", "shop"); got != "8" {
		t.Errorf("footer shop menu %q, want 8", got)
	}
	if got := menuID("sections/footer-group.json", "sections", "footer", "blocks", "care"); got != "9" {
		t.Errorf("customer care menu %q, want 9", got)
	}

	// Without a customer care menu the column keeps Base's own service and account links.
	i.Menus = i.Menus[:2]
	if edits, err = i.themeEdits(); err != nil {
		t.Fatal(err)
	}
	if got := menuID("sections/footer-group.json", "sections", "footer", "blocks", "care"); got != "" {
		t.Errorf("customer care menu %q without a sample menu", got)
	}
}

func TestFooterCopyDoesNotRequireMenus(t *testing.T) {
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	i := &importer{}
	i.Footer.Description = " Oak & stone "
	i.Footer.Signup = "New pieces & <notes>"
	edits, err := i.themeEdits()
	if err != nil {
		t.Fatal(err)
	}
	const path = "sections/footer-group.json"
	if len(edits) != 1 || edits[path] == nil {
		t.Fatal("expected only a footer edit")
	}
	group, err := edits[path](files[path])
	if err != nil {
		t.Fatal(err)
	}
	read := func(keys ...string) any {
		var value any = group
		for _, key := range keys {
			node, _ := value.(map[string]any)
			value = node[key]
		}
		return value
	}
	if got := read("sections", "footer", "blocks", "brand", "blocks", "title", "settings", "text"); got != "Oak & stone" {
		t.Fatalf("brand description = %v", got)
	}
	if got := read("sections", "footer", "blocks", "signup", "settings", "text"); got != "<p>New pieces &amp; &lt;notes&gt;</p>" {
		t.Fatalf("signup copy = %v", got)
	}
}

func TestSummaryDoesNotChangeCustomThemeOrDuplicateFullCopy(t *testing.T) {
	var i importer
	i.Products = []product{{}}
	for _, archive := range []string{"", "custom.zip"} {
		t.Setenv("SAMPLE_THEME_ZIP", archive)
		if archive != "" {
			short := "Small jar"
			i.Products[0].ShortDescription = &short
		}
		edits, err := i.themeEdits()
		if err != nil || edits["templates/product.json"] != nil {
			t.Fatalf("unexpected product edit with archive %q: %v", archive, err)
		}
	}
}
