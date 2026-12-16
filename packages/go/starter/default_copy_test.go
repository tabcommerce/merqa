package starter_test

import (
	"encoding/json"
	"html"
	"regexp"
	"slices"
	"strings"
	"testing"

	"tabcommerce.io/starter"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/settings"
)

// shopperLocales are the storefront translation files the Starter ships; the five admin languages are among them.
var shopperLocales = []string{"en.default", "de", "fr", "es", "zh-CN", "ar", "cs", "da", "fi", "it", "ja", "nb", "nl", "pl", "pt", "sv"}

// copySettings are the settings that hold words a shopper reads, by block or section type.
var copySettings = map[string][]string{
	"heading": {"heading"}, "text": {"text"}, "button": {"label"}, "_collection-card": {"title"}, "_announcement": {"text"},
	"menu": {"heading"}, "email-signup": {"heading", "text"}, "accordion": {"heading", "content"},
}

var hasLetter = regexp.MustCompile(`\pL`)

// starterCopy lists every copy setting of the Starter's JSON templates and section groups: file → values.
func starterCopy(t *testing.T) map[string][]string {
	t.Helper()
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for path, body := range files {
		if !strings.HasSuffix(path, ".json") || !strings.HasPrefix(path, "templates/") && !strings.HasPrefix(path, "sections/") {
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal(themeproto.StripJSONComments(body), &doc); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		var walk func(node any)
		walk = func(node any) {
			switch n := node.(type) {
			case map[string]any:
				if kind, ok := n["type"].(string); ok {
					settings, _ := n["settings"].(map[string]any)
					for _, id := range copySettings[kind] {
						if v, ok := settings[id].(string); ok && hasLetter.MatchString(v) {
							out[path] = append(out[path], v)
						}
					}
				}
				for _, v := range n {
					walk(v)
				}
			case []any:
				for _, v := range n {
					walk(v)
				}
			}
		}
		walk(doc)
	}
	return out
}

// D5 (S6 acceptance): a store in any language read the Starter's announcement, home sections, footer and 404 in
// English, with dollar amounts. The templates ship their copy as theme translation keys instead, so each store reads
// it in its own language, and no translation names a currency.
func TestTemplateCopyReadsInTheStoreLanguage(t *testing.T) {
	copy := starterCopy(t)
	if len(copy) == 0 {
		t.Fatal("found no template copy")
	}
	locales := map[string]map[string]string{}
	for _, name := range shopperLocales {
		locales[name] = flatLocale(t, name)
	}
	for path, values := range copy {
		for _, v := range values {
			key, ok := strings.CutPrefix(v, settings.SchemaKeyPrefix)
			if !ok {
				t.Errorf("%s: copy %q is not a translation key", path, v)
				continue
			}
			if strings.HasSuffix(key, "_html") != strings.HasPrefix(locales["en.default"][key], "<") {
				t.Errorf("%s: %s must end in _html exactly when it is markup", path, key)
			}
			for name, locale := range locales {
				text := locale[key]
				if strings.TrimSpace(text) == "" {
					t.Errorf("%s: %s lacks %s", path, name, key)
				}
				if strings.ContainsAny(text, "$€£¥") {
					t.Errorf("%s %s: %q names a currency", name, key, text)
				}
			}
		}
	}
}

// The 404 page and its announcement bar render in German for a German store.
func TestNotFoundPageReadsInGerman(t *testing.T) {
	r, _ := reader(t)
	// Exercise the optional announcement with its actual translated default.
	const header = "sections/header-group.json"
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	var group map[string]any
	if err := json.Unmarshal(files[header], &group); err != nil {
		t.Fatal(err)
	}
	sections, _ := group["sections"].(map[string]any)
	announcement, _ := sections["announcement"].(map[string]any)
	if announcement["disabled"] != true {
		t.Fatal("expected the placeholder announcement to be off by default")
	}
	delete(announcement, "disabled")
	enabled, err := json.Marshal(group)
	if err != nil {
		t.Fatal(err)
	}
	r = themeproto.OverlayReader{Base: r, Files: map[string][]byte{header: enabled}}
	german := flatLocale(t, "de")
	out, err := client.RenderPage(workerContext(t), r, "404", bindings(), client.Options{Locale: "de_DE"})
	if err != nil {
		t.Fatal(err)
	}
	page := string(out)
	for _, english := range []string{"We couldn&#39;t find that page", "We couldn't find that page", "Continue shopping", "Free shipping on orders over", "About our store", "translation missing", "t:sections."} {
		if strings.Contains(page, english) {
			t.Errorf("the German 404 page reads %q", english)
		}
	}
	for _, key := range []string{"sections.defaults.not_found.heading", "sections.defaults.not_found.button", "sections.defaults.announcement", "sections.defaults.footer.about_heading"} {
		if want := html.EscapeString(german[key]); want == "" || !strings.Contains(page, want) {
			t.Errorf("the German 404 page lacks %s (%q)", key, german[key])
		}
	}
}

// du-forms the German storefront must not use: the Starter speaks to shoppers as "Sie".
var germanDu = regexp.MustCompile(`\b(du|dich|dir|dein|deine|deinen|deinem|deiner|deines|Du|Dein|Deine|Deinen|Deinem|Deiner)\b|\b(Gib|gib|Wähle|wähle|Prüfe|prüfe|Versuche (es|eine|einen|den|die|das)|versuche|Lade|Melde|Kehre|Füge|Warte|warte|Bestätige|Erstelle|Überweise|Entferne|Wende|wende|Lies|lies|Klicke|ändere|Ändere|Setze|setze|Verwende|verwende|Nutze|nutze|Öffne|öffne|Gehe|gehe)\b`)

func TestGermanSpeaksToShoppersAsSie(t *testing.T) {
	for key, text := range flatLocale(t, "de") {
		if germanDu.MatchString(text) {
			t.Errorf("de %s uses du: %q", key, text)
		}
	}
}

// zh-CN carries every English key, translated, with the same placeholders, and nothing English lacks.
func TestChineseMatchesEnglish(t *testing.T) {
	english := flatLocale(t, "en.default")
	chinese := flatLocale(t, "zh-CN")
	same := 0
	for key, text := range english {
		got := chinese[key]
		if strings.TrimSpace(got) == "" {
			t.Errorf("zh-CN lacks %s", key)
			continue
		}
		if want, have := placeholders(text), placeholders(got); !slices.Equal(want, have) {
			t.Errorf("zh-CN %s: placeholders %v, English %v", key, have, want)
		}
		if got == text {
			same++
		}
	}
	if same > 40 {
		t.Errorf("zh-CN: %d strings equal English; untranslated?", same)
	}
	for key := range chinese {
		if _, ok := english[key]; !ok {
			t.Errorf("zh-CN has %s, which English lacks", key)
		}
	}
}

// The merchant's shipping rules supply the threshold.
func TestFreeShippingBarIsOffByDefault(t *testing.T) {
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Current map[string]any `json:"current"`
	}
	if err := json.Unmarshal(themeproto.StripJSONComments(files["config/settings_data.json"]), &data); err != nil {
		t.Fatal(err)
	}
	if v, ok := data.Current["cart_free_shipping"]; ok {
		t.Errorf("settings_data sets a free-shipping threshold of %v", v)
	}
}
