package storefront

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"tabcommerce.io/domain/storefront/account"
	"tabcommerce.io/domain/storefront/checkout"
)

func TestAccountShellHeadersAndAssets(t *testing.T) {
	hostile := `</script><script>alert(1)</script>`
	page := &account.Page{RegistrationNotice: `Read <em>our</em> <a href="/privacy">policy</a>.`, ShopName: "Demo " + hostile, Prefix: "/eu", Market: "eu", LocaleCode: "fr_FR", Locale: "fr-FR", Dir: "ltr",
		Brand:    checkout.Brand{Background: "#fff", Surface: "#ffffff", Text: "#111111", Accent: "#facc15", AccentText: "#111", HeadingFont: "Georgia, serif", BodyFont: "Inter, sans-serif", Radius: 6},
		Logo:     &account.Logo{Src: "https://shop.test/logo.png", Width: 120},
		Policies: []account.Policy{{Title: "Refunds " + hostile, URL: "/eu/refunds/"}},
		Strings:  map[string]string{"login.title": "Connexion " + hostile}}

	w := httptest.NewRecorder()
	if err := writeAccount(w, page, nil, true, false); err != nil {
		t.Fatal(err)
	}
	body, csp := w.Body.String(), w.Header().Get("Content-Security-Policy")
	nonce := regexp.MustCompile(`'nonce-([A-Za-z0-9_-]+)'`).FindStringSubmatch(csp)
	for _, want := range []string{"default-src 'none'", "script-src 'self';", "connect-src 'self';", "frame-ancestors 'none'", "base-uri 'none'"} {
		if nonce == nil || !strings.Contains(csp, want) {
			t.Fatalf("csp %q lacks %q", csp, want)
		}
	}
	for name, want := range map[string]string{"Cache-Control": "private, no-store", "X-Robots-Tag": "noindex", "Referrer-Policy": "same-origin", "X-Content-Type-Options": "nosniff"} {
		if got := w.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	scripts := regexp.MustCompile(`<script[^>]*>`).FindAllString(body, -1)
	if len(scripts) != 1 || !strings.Contains(scripts[0], `src="/__merqa/account.js?v=`+account.ScriptVersion+`"`) {
		t.Fatalf("scripts: %v", scripts)
	}
	styles := regexp.MustCompile(`<style[^>]*>`).FindAllString(body, -1)
	if len(styles) != 1 || !strings.Contains(styles[0], `nonce="`+nonce[1]+`"`) || !strings.Contains(body, `/__merqa/account.css?v=`+account.StyleVersion) {
		t.Fatalf("styles: %v", styles)
	}
	if strings.Contains(body, "alert(1)</script>") || regexp.MustCompile(`\son[a-z]+=`).MatchString(body) {
		t.Fatalf("hostile text reached the page as markup:\n%s", body)
	}
	// A yellow accent does not read on the white cards: links there are darkened until they do.
	if !strings.Contains(body, "--merqa-ac-section-link:") || strings.Contains(body, "--merqa-link:#facc15") || !strings.Contains(body, `id="merqa-account-nav"`) || !strings.Contains(body, `href="/eu/"`) || !strings.Contains(body, `lang="fr-FR"`) {
		t.Fatalf("brand or links missing:\n%s", body)
	}
	raw := regexp.MustCompile(`data-config="([^"]*)"`).FindStringSubmatch(body)
	var config account.Config
	if raw == nil || json.Unmarshal([]byte(html.UnescapeString(raw[1])), &config) != nil {
		t.Fatalf("config attribute: %v", raw)
	}
	if config.RegistrationNotice != page.RegistrationNotice || config.Prefix != "/eu" || config.Market != "eu" || config.LocaleCode != "fr_FR" || config.Preview || config.Strings["login.title"] != "Connexion "+hostile {
		t.Fatalf("config: %+v", config)
	}

	// Editor previews: sample data, framed by the Admin only.
	w = httptest.NewRecorder()
	if err := writeAccount(w, page, &account.Preview{AdminOrigin: "https://admin.test", Session: "s-1", Sequence: 4}, true, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors https://admin.test") || !strings.Contains(w.Body.String(), "&#34;preview&#34;:true") || !strings.Contains(w.Body.String(), "&#34;session&#34;:&#34;s-1&#34;") {
		t.Fatalf("preview: %q", w.Header().Get("Content-Security-Policy"))
	}

	if strings.Contains(w.Body.String(), `type="module"`) {
		t.Fatal("opaque editor iframe would require CORS for module startup")
	}

	// Assets are immutable only under their content version.
	h := NewHandler(Deps{})
	for _, tc := range []struct{ path, cache, ctype string }{
		{"/__merqa/account.js?v=" + account.ScriptVersion, "public, max-age=31536000, immutable", "text/javascript; charset=utf-8"},
		{"/__merqa/account.js?v=old", "no-cache", "text/javascript; charset=utf-8"},
		{"/__merqa/account.css?v=" + account.StyleVersion, "public, max-age=31536000, immutable", "text/css; charset=utf-8"},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "https://shop.test"+tc.path, nil)
		if strings.HasPrefix(tc.path, "/__merqa/account.js") {
			h.accountJS(w, r)
		} else {
			h.accountCSS(w, r)
		}
		if w.Header().Get("Cache-Control") != tc.cache || w.Header().Get("Content-Type") != tc.ctype || w.Body.Len() == 0 {
			t.Errorf("%s: %q %q %d", tc.path, w.Header().Get("Cache-Control"), w.Header().Get("Content-Type"), w.Body.Len())
		}
	}
}

// The account center always shows its own header, as Shopify's customer
// accounts do, and no theme stylesheet is allowed onto the page.
func TestAccountShellKeepsItsOwnHeader(t *testing.T) {
	page := &account.Page{ShopName: "Demo", Locale: "en", Dir: "ltr"}
	w := httptest.NewRecorder()
	if err := writeAccount(w, page, nil, true, false); err != nil {
		t.Fatal(err)
	}
	body, csp := w.Body.String(), w.Header().Get("Content-Security-Policy")
	if !strings.Contains(body, `class="merqa-ac-header"`) || !strings.Contains(body, `id="merqa-account-nav"`) || strings.Contains(body, "shadowrootmode") {
		t.Fatalf("header:\n%s", body)
	}
	if !strings.Contains(csp, "style-src 'self' 'nonce-") {
		t.Fatalf("csp: %s", csp)
	}
	if style := csp[strings.Index(csp, "style-src"):]; strings.Contains(style[:strings.Index(style, ";")], "https:") {
		t.Fatalf("theme stylesheets allowed: %s", csp)
	}
}

func TestSubscriptionCardPolicy(t *testing.T) {
	w := httptest.NewRecorder()
	if err := writeAccountShell(w, &account.Page{}, nil, true, false, true); err != nil {
		t.Fatal(err)
	}
	csp := w.Header().Get("Content-Security-Policy")
	for _, origin := range []string{"script-src 'self' https://js.stripe.com", "frame-src https://js.stripe.com", "connect-src 'self' https://api.stripe.com"} {
		if !strings.Contains(csp, origin) {
			t.Fatalf("missing %s in %s", origin, csp)
		}
	}
}
