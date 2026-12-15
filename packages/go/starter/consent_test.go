package starter_test

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"tabcommerce.io/starter"
	"tabcommerce.io/themeproto/values"
)

var consentKeys = []string{"title", "text", "accept", "reject", "manage", "dialog_title", "essential", "essential_text", "analytics", "analytics_text", "marketing", "marketing_text", "save", "settings", "policy", "gpc", "saved"}

func consentLocale(t *testing.T, name string) map[string]string {
	t.Helper()
	raw, err := starter.LocaleFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var file struct{ Consent map[string]string }
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	return file.Consent
}

// Every shopper-facing word of the banner, the dialog and the footer control
// is a theme string in each language the theme ships (storefront-consent.md
// "Admin and theme handoff").
func TestStarterConsentStringsInEveryLocale(t *testing.T) {
	for _, name := range []string{"en.default", "de", "fr", "es", "ar", "ja", "nl", "pl", "it", "pt", "sv", "da", "nb", "fi", "cs"} {
		labels := consentLocale(t, name)
		if len(labels) != len(consentKeys) {
			t.Errorf("%s: %d consent strings, want %d", name, len(labels), len(consentKeys))
		}
		for _, key := range consentKeys {
			if strings.TrimSpace(labels[key]) == "" {
				t.Errorf("%s: consent.%s is missing", name, key)
			}
		}
		if name != "en.default" && labels["accept"] == consentLocale(t, "en.default")["accept"] {
			t.Errorf("%s: consent.accept is not translated", name)
		}
	}
}

func consentBindings(mode string) values.Bindings {
	b := bindings()
	b["shop"].(map[string]interface{})["policies"] = []interface{}{
		map[string]interface{}{"type": "terms", "title": "Terms", "url": "/terms/"},
		map[string]interface{}{"type": "privacy", "title": "Privacy", "url": "/privacy-policy/"},
	}
	if mode != "" {
		b["consent"] = map[string]interface{}{"mode": mode}
	}
	return b
}

func attr(tag, name string) string {
	m := regexp.MustCompile(`\b` + name + `="([^"]*)"`).FindStringSubmatch(tag)
	if m == nil {
		return ""
	}
	return m[1]
}

// A market that asks before tracking gets the banner, the choice dialog and a
// privacy control on every page; accept and reject are the same control in
// the same style. A market that does not ask gets the dialog and the control
// without the banner, and Base never asks the platform for its generic controls.
func TestStarterConsentControls(t *testing.T) {
	html := renderWith(t, nil, "page", consentBindings("required"))
	root := between(html, "<merqa-consent", "</merqa-consent>")
	if root == "" {
		t.Fatal("required market: no consent controls")
	}
	if strings.Contains(html, "data-merqa-consent-controls") {
		t.Error("Base renders the platform's generic controls as well")
	}
	banner := between(root, "data-consent-banner", "</section>")
	if !strings.Contains(root, `role="region"`) || !strings.Contains(root, `aria-labelledby="merqa-consent-title"`) || !strings.Contains(banner, "Your privacy") {
		t.Errorf("banner is not a labelled region: %s", banner)
	}
	buttons := regexp.MustCompile(`<button[^>]*data-consent-choice="(accept|reject)"[^>]*>([^<]*)</button>`).FindAllStringSubmatch(banner, -1)
	if len(buttons) != 2 {
		t.Fatalf("banner: %d accept/reject buttons, want 2", len(buttons))
	}
	if attr(buttons[0][0], "class") != attr(buttons[1][0], "class") || attr(buttons[0][0], "class") == "" {
		t.Errorf("accept and reject differ: %q %q", buttons[0][0], buttons[1][0])
	}
	if !strings.Contains(banner, ">Accept all</button>") || !strings.Contains(banner, ">Reject all</button>") || !strings.Contains(banner, "data-consent-manage") {
		t.Errorf("banner choices: %s", banner)
	}
	if strings.Count(root, `href="/privacy-policy/"`) != 2 {
		t.Errorf("privacy policy link in banner and dialog: %d", strings.Count(root, `href="/privacy-policy/"`))
	}

	dialog := between(root, "<dialog", "</dialog>")
	switches := regexp.MustCompile(`<input[^>]*role="switch"[^>]*>`).FindAllString(dialog, -1)
	if len(switches) != 3 {
		t.Fatalf("dialog: %d switches, want essential, analytics and marketing", len(switches))
	}
	for _, s := range switches {
		id := attr(s, "id")
		if id == "" || !strings.Contains(dialog, `for="`+id+`"`) || attr(s, "aria-describedby") == "" {
			t.Errorf("switch without a name and description: %s", s)
		}
	}
	if !strings.Contains(switches[0], "checked") || !strings.Contains(switches[0], "disabled") {
		t.Errorf("essential is not shown as always on: %s", switches[0])
	}
	for _, name := range []string{"analytics", "marketing"} {
		if !strings.Contains(dialog, `data-consent-purpose="`+name+`"`) {
			t.Errorf("dialog lacks the %s switch", name)
		}
	}
	dialogButtons := regexp.MustCompile(`<button[^>]*data-consent-choice="(accept|reject)"[^>]*>`).FindAllString(dialog, -1)
	if len(dialogButtons) != 2 || attr(dialogButtons[0], "class") != attr(dialogButtons[1], "class") {
		t.Errorf("dialog accept and reject differ: %q", dialogButtons)
	}
	if !strings.Contains(dialog, `data-consent-choice="save"`) || !strings.Contains(dialog, "Helps the shop see which pages are visited.") {
		t.Errorf("dialog wording: %s", dialog)
	}

	// The default footer has its policy row (Policies and links): one control there; the
	// layout's fallback stays in the page for footers without one and CSS hides it.
	footer := between(html, `data-merqa-section-group="footer-group"`, "<merqa-consent")
	if strings.Count(footer, "data-consent-open") != 1 || !strings.Contains(footer, ">Privacy settings</button>") {
		t.Errorf("footer control: %d", strings.Count(footer, "data-consent-open"))
	}
	if !strings.Contains(root, "data-consent-fallback") {
		t.Error("no fallback control")
	}
	// The footer's own policy row, with the Policies and links section removed.
	own := map[string][]byte{"sections/footer-group.json": []byte(`{"type":"footer","name":"Footer","sections":{"footer":{"type":"footer","settings":{"show_policies":true}}},"order":["footer"]}`)}
	if html := renderWith(t, own, "page", consentBindings("required")); strings.Count(between(html, `data-merqa-section-group="footer-group"`, "<merqa-consent"), "data-consent-open") != 1 {
		t.Error("footer policy row lacks the control")
	}
	// No footer control at all: only the fallback remains, and the stylesheet shows it.
	bare := map[string][]byte{"sections/footer-group.json": []byte(`{"type":"footer","name":"Footer","sections":{"footer":{"type":"footer","settings":{"show_policies":false}}},"order":["footer"]}`)}
	if html := renderWith(t, bare, "page", consentBindings("required")); strings.Count(html, "data-consent-open") != 1 || !strings.Contains(html, "data-consent-fallback") {
		t.Errorf("fallback: %d controls", strings.Count(html, "data-consent-open"))
	}
	files, _ := starter.Files()
	if !regexp.MustCompile(`:has\([^)]*\[data-consent-open\]`).Match(files["assets/theme.css"]) {
		t.Error("theme.css does not hide the fallback when the footer has a control")
	}

	// A market that does not ask: no banner is ever shown, and the same dialog and footer control let the
	// shopper opt out at any time (storefront-consent.md "Two kinds of market").
	quiet := renderWith(t, nil, "page", consentBindings("legacy"))
	quietRoot := between(quiet, "<merqa-consent", "</merqa-consent>")
	if quietRoot == "" || strings.Contains(quietRoot, "data-consent-banner") || strings.Contains(quiet, "data-merqa-consent-controls") {
		t.Errorf("no-ask market: want the choice dialog without a banner or the platform's controls: %s", quietRoot)
	}
	for _, want := range []string{"<dialog", `data-consent-purpose="analytics"`, `data-consent-purpose="marketing"`, `data-consent-choice="reject"`, `data-consent-choice="save"`, "data-consent-fallback"} {
		if !strings.Contains(quietRoot, want) {
			t.Errorf("no-ask market: privacy settings lack %s", want)
		}
	}
	if footer := between(quiet, `data-merqa-section-group="footer-group"`, "<merqa-consent"); strings.Count(footer, "data-consent-open") != 1 || !strings.Contains(footer, ">Privacy settings</button>") {
		t.Errorf("no-ask market: footer control: %d", strings.Count(footer, "data-consent-open"))
	}
	if html := renderWith(t, own, "page", consentBindings("legacy")); strings.Count(between(html, `data-merqa-section-group="footer-group"`, "<merqa-consent"), "data-consent-open") != 1 {
		t.Error("no-ask market: footer policy row lacks the control")
	}
	if html := renderWith(t, bare, "page", consentBindings("legacy")); strings.Count(html, "data-consent-open") != 1 || !strings.Contains(html, "data-consent-fallback") {
		t.Errorf("no-ask market fallback: %d controls", strings.Count(html, "data-consent-open"))
	}
	// A page rendered without a consent mode (an engine before it) gets none of it.
	html = renderWith(t, nil, "page", consentBindings(""))
	for _, unwanted := range []string{"<merqa-consent", "data-consent-open", "Privacy settings", "data-merqa-consent-controls"} {
		if strings.Contains(html, unwanted) {
			t.Errorf("no mode renders %s", unwanted)
		}
	}
	// Without a published privacy page there is no dead link.
	none := consentBindings("required")
	none["shop"].(map[string]interface{})["policies"] = []interface{}{}
	if html := renderWith(t, nil, "page", none); strings.Contains(between(html, "<merqa-consent", "</merqa-consent>"), "<a ") {
		t.Error("privacy link without a privacy page")
	}
}
