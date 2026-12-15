package themeeditor_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"tabcommerce.io/domain/themeeditor"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/rendertest"
	"tabcommerce.io/themeproto/settings"
)

func editorFiles() map[string][]byte {
	return map[string][]byte{
		"layout/theme.liquid":         []byte(`<html>{% sections 'header-group' %}{{ content_for_layout }}{% sections 'footer-group' %}</html>`),
		"layout/password.liquid":      []byte(`<html>{{ content_for_layout }}</html>`),
		"sections/header-group.json":  []byte(`/* group */ {"type":"header","name":"Header group","sections":{},"order":[]}`),
		"sections/footer-group.json":  []byte(`{"type":"footer","name":"Footer group","sections":{},"order":[]}`),
		"sections/hero.liquid":        []byte(`<div></div>{% schema %}{"name":"Hero banner","settings":[{"type":"text","id":"title","label":"Title"}],"blocks":[{"type":"@theme"},{"type":"button","name":"Button"}],"presets":[{"name":"Hero"}],"disabled_on":{"groups":["header"]}}{% endschema %}`),
		"sections/broken.liquid":      []byte(`{% schema %}not json{% endschema %}`),
		"blocks/text.liquid":          []byte(`{% schema %}{"name":"Text","settings":[]}{% endschema %}`),
		"snippets/x.liquid":           []byte(`{{ x }}`),
		"assets/theme.css":            []byte(`body{}`),
		"templates/index.json":        []byte(`{"sections":{},"order":[]}`),
		"templates/product.alt.json":  []byte(`{"layout":"password","sections":{},"order":[]}`),
		"templates/gift_card.liquid":  []byte(`<p></p>`),
		"config/settings_data.json":   []byte(`{"current":{}}`),
		"config/settings_schema.json": []byte(`[{"name":"theme_info","theme_contract_version":1},{"name":"Colors","settings":[{"type":"color","id":"accent","label":"Accent"}]}]`),
		settings.CheckoutLayoutPath:   []byte(`{"layout":"one_column"}`),
	}
}

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// The context is built from theme files alone (the API reads them from the
// database, the CLI from the workspace): templates, groups, layout groups,
// the editable documents with their hashes, and the schemas.
func TestContextMatchesThemeFiles(t *testing.T) {
	files := editorFiles()
	c, err := themeeditor.ContextFromReader(workerContext(t), themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: files}, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.ContractVersion != 1 || len(c.SettingsSchema) != 1 || c.SettingsSchema[0].Name != "Colors" {
		t.Fatalf("settings schema %d %+v", c.ContractVersion, c.SettingsSchema)
	}
	wantTemplates := map[string]string{"index": "theme", "product.alt": "password"}
	if len(c.Templates) != len(wantTemplates) {
		t.Fatalf("templates %+v", c.Templates)
	}
	for _, tpl := range c.Templates {
		if wantTemplates[tpl.Name] != tpl.Layout || tpl.Path != "templates/"+tpl.Name+".json" {
			t.Errorf("template %+v", tpl)
		}
	}
	groups := map[string]themeeditor.SectionGroup{}
	for _, g := range c.SectionGroups {
		groups[g.Name] = g
	}
	if g := groups["header-group"]; g.Type != "header" || g.Label != "Header group" || g.Path != "sections/header-group.json" {
		t.Errorf("header group %+v", g)
	}
	if got := c.LayoutGroups["theme"]; len(got) != 2 || got[0] != "header-group" || got[1] != "footer-group" {
		t.Errorf("layout groups %v", c.LayoutGroups)
	}
	if got, ok := c.LayoutGroups["password"]; !ok || got == nil || len(got) != 0 {
		t.Errorf("a layout without groups lists none: %v", c.LayoutGroups)
	}
	want := map[string]bool{"templates/index.json": true, "templates/product.alt.json": true, "sections/header-group.json": true, "sections/footer-group.json": true, "config/settings_data.json": true, settings.CheckoutLayoutPath: true}
	if len(c.Documents) != len(want) {
		t.Fatalf("documents %d, want %d", len(c.Documents), len(want))
	}
	for i, d := range c.Documents {
		if !want[d.Path] || d.Content != string(files[d.Path]) || d.SHA256 != hash(files[d.Path]) {
			t.Errorf("document %s: %q %s", d.Path, d.Content, d.SHA256)
		}
		if i > 0 && c.Documents[i-1].Path >= d.Path {
			t.Errorf("documents are not in path order")
		}
		if !themeeditor.IsDocument(d.Path) {
			t.Errorf("%s is listed but not a document", d.Path)
		}
	}
	hero, ok := c.SectionSchemas["hero"]
	if !ok || hero.Name != "Hero banner" || !hero.AcceptsThemeBlocks || len(hero.Blocks) != 1 || len(hero.Presets) != 1 || hero.DisabledOn == nil {
		t.Errorf("hero %+v", hero)
	}
	if _, ok := c.SectionSchemas["broken"]; ok {
		t.Error("a section without a valid schema is not offered")
	}
	if b := c.BlockSchemas["text"]; b.Name != "Text" || b.Settings == nil {
		t.Errorf("text block %+v", b)
	}

	// Building from a file list (the API's path) gives the same context,
	// keeping a stored hash instead of recomputing it.
	var list []themeeditor.File
	for p, b := range files {
		list = append(list, themeeditor.File{Path: p, Content: b, SHA256: hash(b)})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Path < list[j].Path })
	again, err := themeeditor.BuildLocalizedContext(workerContext(t), list, "")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(c)
	b, _ := json.Marshal(again)
	if string(a) != string(b) {
		t.Errorf("file list context differs:\n%s\n%s", a, b)
	}
	if !strings.Contains(string(a), `"contract_version":1`) {
		t.Errorf("json shape %s", a)
	}
}

// Schema strings written as t: keys reach the editor in the merchant's language: section, block, preset, setting,
// option and settings group names, with the theme's default language for keys a language lacks.
func TestContextTranslatesSchemaKeys(t *testing.T) {
	files := map[string][]byte{
		"sections/hero.liquid":           []byte(`{% schema %}{"name":"t:names.hero","settings":[{"type":"select","id":"size","label":"t:labels.size","info":"t:info.size","options":[{"value":"s","label":"t:labels.small"}]},{"type":"header","content":"t:labels.layout"}],"blocks":[{"type":"button","name":"t:names.button","settings":[{"type":"text","id":"label","label":"t:labels.label","placeholder":"t:labels.shop_now"}]}],"presets":[{"name":"t:names.hero","category":"t:names.banners"}]}{% endschema %}`),
		"blocks/text.liquid":             []byte(`{% schema %}{"name":"t:names.text","settings":[{"type":"range","id":"gap","label":"Gap","unit":"t:labels.px","min":0,"max":4,"step":1,"default":0}]}{% endschema %}`),
		"sections/header-group.json":     []byte(`{"type":"header","name":"t:names.header_group","sections":{},"order":[]}`),
		"config/settings_schema.json":    []byte(`[{"name":"theme_info","theme_contract_version":1},{"name":"t:names.colors","settings":[{"type":"color_scheme_group","id":"schemes","definition":[{"type":"color","id":"bg","label":"t:labels.background"}]}]}]`),
		"locales/en.default.schema.json": []byte(`{"names":{"hero":"Hero","button":"Button","banners":"Banners","text":"Text","header_group":"Header","colors":"Colors"},"labels":{"size":"Size","small":"Small","layout":"Layout","label":"Label","shop_now":"Shop now","px":"px","background":"Background"},"info":{"size":"How large it looks."}}`),
		"locales/zh-CN.schema.json":      []byte(`{"names":{"hero":"主视觉","button":"按钮","banners":"横幅","text":"文本","header_group":"页眉","colors":"颜色"},"labels":{"size":"尺寸","small":"小","layout":"布局","label":"标签","shop_now":"立即选购","background":"背景"},"info":{"size":"显示大小。"}}`),
	}
	c, err := themeeditor.ContextFromReader(workerContext(t), themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: files}, "zh-CN")
	if err != nil {
		t.Fatal(err)
	}
	hero := c.SectionSchemas["hero"]
	got := []string{hero.Name, hero.Settings[0].Label, hero.Settings[0].Info, hero.Settings[0].Options[0].Label, hero.Settings[1].Content,
		hero.Blocks[0].Name, hero.Blocks[0].Settings[0].Label, hero.Blocks[0].Settings[0].Placeholder, hero.Presets[0].Name, hero.Presets[0].Category,
		c.BlockSchemas["text"].Name, c.BlockSchemas["text"].Settings[0].Unit, c.SectionGroups[0].Label, c.SettingsSchema[0].Name, c.SettingsSchema[0].Settings[0].Definition[0].Label}
	want := []string{"主视觉", "尺寸", "显示大小。", "小", "布局", "按钮", "标签", "立即选购", "主视觉", "横幅", "文本", "px", "页眉", "颜色", "背景"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("translated schema:\n got %v\nwant %v", got, want)
	}
	var list []themeeditor.File
	for p, b := range files {
		list = append(list, themeeditor.File{Path: p, Content: b})
	}
	again, err := themeeditor.BuildLocalizedContext(workerContext(t), list, "")
	if err != nil {
		t.Fatal(err)
	}
	if name := again.SectionSchemas["hero"].Name; name != "Hero" {
		t.Fatalf("without a locale the default language is used: %q", name)
	}
	for _, d := range c.Documents {
		if strings.HasPrefix(d.Path, "locales/") {
			t.Fatalf("schema translations are read, never edited: %s", d.Path)
		}
	}
}

func workerContext(t *testing.T) context.Context {
	return client.WithExecutor(t.Context(), rendertest.New(t).Run)
}
