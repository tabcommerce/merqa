package starter_test

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"tabcommerce.io/domain/themeeditor"
	"tabcommerce.io/starter"
	"tabcommerce.io/themeproto/settings"
)

// pluralCounts are the flat count keys the checkout, receipt and account bundles read with a count: a language with
// few/many forms (Polish) ships <key>_few and <key>_many beside them (packages/web/checkout/src/strings.ts pluralKey).
var pluralCounts = []string{
	"checkout.items_other", "checkout.transit_days", "checkout.transit_range", "checkout.pickup_parcels",
	"checkout.purchase_frequency", "checkout.purchase_consent",
	"order_received.items_other", "customer.account.items", "customer.subscriptions.weeks",
}

// pluralExtra reports whether key is a plural form beyond one/other of a key the default locale has: a nested
// form (collections.product_count.few beside .other) or a bundle count form (checkout.items_few for items_other).
func pluralExtra(key string, base map[string]bool) bool {
	for _, form := range []string{"zero", "two", "few", "many"} {
		if stem, ok := strings.CutSuffix(key, "."+form); ok && base[stem+".other"] {
			return true
		}
		if stem, ok := strings.CutSuffix(key, "_"+form); ok && (slices.Contains(pluralCounts, stem) || slices.Contains(pluralCounts, stem+"_other")) {
			return true
		}
	}
	return false
}

func flatLocale(t *testing.T, name string) map[string]string {
	t.Helper()
	raw, err := starter.LocaleFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	out := map[string]string{}
	var walk func(prefix string, node map[string]any)
	walk = func(prefix string, node map[string]any) {
		for k, v := range node {
			switch v := v.(type) {
			case map[string]any:
				walk(prefix+k+".", v)
			case string:
				out[prefix+k] = v
			default:
				t.Errorf("%s: %s%s is not a string", name, prefix, k)
			}
		}
	}
	walk("", tree)
	return out
}

var placeholder = regexp.MustCompile(`\{\{\s*\w+\s*\}\}|\{\w+\}|%[nat]|\[count\]`)

func placeholders(text string) []string {
	found := placeholder.FindAllString(strings.ReplaceAll(strings.ReplaceAll(text, "{{ ", "{{"), " }}", "}}"), -1)
	slices.Sort(found)
	return slices.Compact(found)
}

// Dutch and Polish carry every English key, translated, with the same placeholders; Polish carries its few and
// many forms wherever English has a count form, so no count reads in a wrong plural.
func TestDutchAndPolishMatchEnglish(t *testing.T) {
	english := flatLocale(t, "en.default")
	base := map[string]bool{}
	for key := range english {
		base[key] = true
	}
	for _, name := range []string{"nl", "pl"} {
		locale := flatLocale(t, name)
		same := 0
		for key, text := range english {
			got, ok := locale[key]
			if !ok || strings.TrimSpace(got) == "" {
				t.Errorf("%s lacks %s", name, key)
				continue
			}
			if want, have := placeholders(text), placeholders(got); !slices.Equal(want, have) {
				t.Errorf("%s %s: placeholders %v, English %v", name, key, have, want)
			}
			if got == text {
				same++
			}
		}
		// Brand names, codes and words both languages share (IBAN, BIC, Marketing, Status, Sale) stay as they are.
		if same > 40 {
			t.Errorf("%s: %d strings equal English; untranslated?", name, same)
		}
		for key, text := range locale {
			if base[key] {
				continue
			}
			if !pluralExtra(key, base) {
				t.Errorf("%s has %s, which English lacks", name, key)
				continue
			}
			stem := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(key, "few"), "many"), "."), "_")
			ref := english[stem+".other"]
			if ref == "" {
				ref = english[stem+"_other"]
			}
			if ref == "" {
				ref = english[stem]
			}
			if want, have := placeholders(ref), placeholders(text); !slices.Equal(want, have) {
				t.Errorf("%s %s: placeholders %v, English %v", name, key, have, want)
			}
		}
	}
	polish := flatLocale(t, "pl")
	for key := range english {
		if stem, ok := strings.CutSuffix(key, ".other"); ok {
			for _, form := range []string{"few", "many"} {
				if polish[stem+"."+form] == "" {
					t.Errorf("pl lacks %s.%s", stem, form)
				}
			}
		}
	}
	for _, key := range pluralCounts {
		stem := strings.TrimSuffix(key, "_other")
		for _, form := range []string{"few", "many"} {
			if polish[stem+"_"+form] == "" {
				t.Errorf("pl lacks %s_%s", stem, form)
			}
		}
	}
	for key := range flatLocale(t, "nl") {
		if !base[key] {
			t.Errorf("nl has %s: Dutch counts have only one and other", key)
		}
	}
}

// sevenLanguages are the languages added after Dutch and Polish (plan 2026-11-30-shopper-seven-languages), each with
// the plural forms it needs beyond one/other: Czech integers take few (2–4); its many is for fractions, which no count
// shows. The others count with one and other only.
var sevenLanguages = map[string][]string{
	"it": nil,
	"pt": nil,
	"sv": nil,
	"da": nil,
	"nb": nil,
	"fi": nil,
	"cs": []string{"few"},
}

// TestSevenShopperLanguagesMatchEnglish: each carries every English key, translated, with the same placeholders, and
// exactly the extra plural forms its language needs wherever English has a count form.
func TestSevenShopperLanguagesMatchEnglish(t *testing.T) {
	english := flatLocale(t, "en.default")
	base := map[string]bool{}
	for key := range english {
		base[key] = true
	}
	for name, forms := range sevenLanguages {
		locale := flatLocale(t, name)
		same := 0
		for key, text := range english {
			got, ok := locale[key]
			if !ok || strings.TrimSpace(got) == "" {
				t.Errorf("%s lacks %s", name, key)
				continue
			}
			if want, have := placeholders(text), placeholders(got); !slices.Equal(want, have) {
				t.Errorf("%s %s: placeholders %v, English %v", name, key, have, want)
			}
			if got == text {
				same++
			}
		}
		// Brand names, codes and words shared with English (IBAN, BIC, Marketing, Newsletter) stay as they are.
		if same > 40 {
			t.Errorf("%s: %d strings equal English; untranslated?", name, same)
		}
		for key, text := range locale {
			if base[key] {
				continue
			}
			form := key[max(strings.LastIndexAny(key, "._")+1, 0):]
			if !pluralExtra(key, base) || !slices.Contains(forms, form) {
				t.Errorf("%s has %s, which English lacks", name, key)
				continue
			}
			stem := strings.TrimSuffix(key[:len(key)-len(form)], ".")
			stem = strings.TrimSuffix(stem, "_")
			ref := english[stem+".other"]
			if ref == "" {
				ref = english[stem+"_other"]
			}
			if ref == "" {
				ref = english[stem]
			}
			if want, have := placeholders(ref), placeholders(text); !slices.Equal(want, have) {
				t.Errorf("%s %s: placeholders %v, English %v", name, key, have, want)
			}
		}
		for _, form := range forms {
			for key := range english {
				if stem, ok := strings.CutSuffix(key, ".other"); ok && locale[stem+"."+form] == "" {
					t.Errorf("%s lacks %s.%s", name, stem, form)
				}
			}
			for _, key := range pluralCounts {
				if stem := strings.TrimSuffix(key, "_other"); locale[stem+"_"+form] == "" {
					t.Errorf("%s lacks %s_%s", name, stem, form)
				}
			}
		}
	}
}

var starterSchemaTagRE = regexp.MustCompile(`(?s)\{%-?\s*schema\s*-?%\}(.*?)\{%-?\s*endschema\s*-?%\}`)

func flattenSchemaJSON(t *testing.T, path string, raw []byte) map[string]string {
	t.Helper()
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	out := map[string]string{}
	var walk func(prefix string, node map[string]any)
	walk = func(prefix string, node map[string]any) {
		for k, v := range node {
			switch v := v.(type) {
			case map[string]any:
				walk(prefix+k+".", v)
			case string:
				out[prefix+k] = v
			default:
				t.Errorf("%s: %s%s is not a string", path, prefix, k)
			}
		}
	}
	walk("", tree)
	return out
}

// TestSchemaStringsTranslated verifies every user-facing Base schema string uses a
// t: key that resolves in en.default, es, fr, de and zh-CN without leftover keys.
func TestSchemaStringsTranslated(t *testing.T) {
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	referenced := map[string]bool{}
	record := func(path, field, val string) {
		if strings.TrimSpace(val) == "" {
			return
		}
		key, ok := strings.CutPrefix(val, settings.SchemaKeyPrefix)
		if !ok {
			t.Errorf("%s (%s): untranslated schema string %q", path, field, val)
			return
		}
		key = strings.TrimSpace(key)
		if key == "" {
			t.Errorf("%s (%s): empty t: key", path, field)
			return
		}
		referenced[key] = true
	}
	var walkSettings func(path string, list []any)
	walkSettings = func(path string, list []any) {
		for _, item := range list {
			st, ok := item.(map[string]any)
			if !ok {
				continue
			}
			for _, f := range []string{"label", "info", "content"} {
				if v, ok := st[f].(string); ok {
					record(path, f, v)
				}
			}
			if ph, ok := st["placeholder"].(string); ok && !strings.HasPrefix(ph, "http") {
				record(path, "placeholder", ph)
			}
			if opts, ok := st["options"].([]any); ok {
				for _, opt := range opts {
					if m, ok := opt.(map[string]any); ok {
						if l, ok := m["label"].(string); ok {
							record(path, "option.label", l)
						}
					}
				}
			}
			if def, ok := st["definition"].([]any); ok {
				walkSettings(path, def)
			}
		}
	}
	var walkSchema func(path string, obj map[string]any, skipName bool)
	walkSchema = func(path string, obj map[string]any, skipName bool) {
		if !skipName {
			if name, ok := obj["name"].(string); ok {
				record(path, "name", name)
			}
		}
		if settings, ok := obj["settings"].([]any); ok {
			walkSettings(path, settings)
		}
		if blocks, ok := obj["blocks"].([]any); ok {
			for _, item := range blocks {
				if b, ok := item.(map[string]any); ok {
					walkSchema(path, b, false)
				}
			}
		}
		if presets, ok := obj["presets"].([]any); ok {
			for _, item := range presets {
				if p, ok := item.(map[string]any); ok {
					if name, ok := p["name"].(string); ok {
						record(path, "preset.name", name)
					}
					if cat, ok := p["category"].(string); ok {
						record(path, "preset.category", cat)
					}
				}
			}
		}
	}

	paths, err := starter.Paths()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		switch {
		case (strings.HasPrefix(p, "sections/") || strings.HasPrefix(p, "blocks/")) && strings.HasSuffix(p, ".liquid"):
			m := starterSchemaTagRE.FindSubmatch(files[p])
			if m == nil {
				continue
			}
			var obj map[string]any
			if err := json.Unmarshal(m[1], &obj); err != nil {
				t.Fatalf("%s schema JSON: %v", p, err)
			}
			walkSchema(p, obj, false)
		case strings.HasPrefix(p, "sections/") && strings.HasSuffix(p, "-group.json"):
			var obj map[string]any
			if err := json.Unmarshal(files[p], &obj); err != nil {
				t.Fatalf("%s JSON: %v", p, err)
			}
			if name, ok := obj["name"].(string); ok {
				record(p, "name", name)
			}
		case p == "config/settings_schema.json":
			var groups []map[string]any
			if err := json.Unmarshal(files[p], &groups); err != nil {
				t.Fatalf("%s JSON: %v", p, err)
			}
			for _, g := range groups {
				walkSchema(p, g, g["name"] == "theme_info")
			}
		}
	}

	schemaLocales := []struct {
		code    string
		file    string
		maxSame int
	}{
		{"en", "locales/en.default.schema.json", len(referenced) + 1},
		{"es", "locales/es.schema.json", 80},
		{"fr", "locales/fr.schema.json", 80},
		{"de", "locales/de.schema.json", 80},
		{"zh-CN", "locales/zh-CN.schema.json", 25},
	}
	catalogs := map[string]map[string]string{}
	for _, spec := range schemaLocales {
		raw, ok := files[spec.file]
		if !ok {
			t.Fatalf("missing %s", spec.file)
		}
		flat := flattenSchemaJSON(t, spec.file, raw)
		catalogs[spec.code] = flat
		for key := range referenced {
			if strings.TrimSpace(flat[key]) == "" {
				t.Errorf("%s lacks or has empty %s", spec.file, key)
			}
		}
		for key := range flat {
			if !referenced[key] {
				t.Errorf("%s has unused key %s", spec.file, key)
			}
		}
	}
	english := catalogs["en"]
	for _, spec := range schemaLocales[1:] {
		same := 0
		for key, enText := range english {
			if catalogs[spec.code][key] == enText {
				same++
			}
		}
		if same > spec.maxSame {
			t.Errorf("%s: %d strings match English unchanged (max %d)", spec.file, same, spec.maxSame)
		}
	}

	for _, spec := range schemaLocales {
		words := settings.SchemaLocale(files, spec.code)
		for key := range referenced {
			resolved := settings.SchemaText(settings.SchemaKeyPrefix+key, words)
			if strings.TrimSpace(resolved) == "" || strings.HasPrefix(resolved, settings.SchemaKeyPrefix) {
				t.Errorf("locale %s failed to resolve key %s: got %q", spec.code, key, resolved)
			}
		}
	}

	var list []themeeditor.File
	for _, p := range paths {
		list = append(list, themeeditor.File{Path: p, Content: files[p]})
	}
	zhCtx, err := themeeditor.BuildLocalizedContext(workerContext(t), list, "zh-CN")
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range zhCtx.SectionGroups {
		if strings.TrimSpace(g.Label) == "" || strings.HasPrefix(g.Label, settings.SchemaKeyPrefix) {
			t.Errorf("zh-CN section group %s unresolved label %q", g.Name, g.Label)
		}
	}
	for id, s := range zhCtx.SectionSchemas {
		if strings.TrimSpace(s.Name) == "" || strings.HasPrefix(s.Name, settings.SchemaKeyPrefix) {
			t.Errorf("zh-CN section %s unresolved name %q", id, s.Name)
		}
	}
	for id, b := range zhCtx.BlockSchemas {
		if strings.TrimSpace(b.Name) == "" || strings.HasPrefix(b.Name, settings.SchemaKeyPrefix) {
			t.Errorf("zh-CN block %s unresolved name %q", id, b.Name)
		}
	}
	for _, g := range zhCtx.SettingsSchema {
		if strings.TrimSpace(g.Name) == "" || strings.HasPrefix(g.Name, settings.SchemaKeyPrefix) {
			t.Errorf("zh-CN settings group unresolved name %q", g.Name)
		}
	}
}
