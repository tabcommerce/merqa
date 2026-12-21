package imports

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestWooAuthorization(t *testing.T) {
	m := newMigration(t, 0)
	ctx := t.Context()
	s := m.must(m.service.OpenSession(ctx, m.actor))
	begin := func() string {
		s = m.must(m.service.ConnectSource(ctx, m.actor, s.ID, s.Revision, m.site.URL))
		u, err := url.Parse(s.AuthorizationURL)
		if err != nil || u.Path != "/wc-auth/v1/authorize" || u.Query().Get("scope") != "read" || u.Query().Get("callback_url") != "https://admin.example/api/v1/imports/woo/callback" || s.State != SessionPairing {
			t.Fatal("unexpected authorization")
		}
		return u.Query().Get("user_id")
	}
	first := begin()
	m.clock = m.clock.Add(16 * time.Minute)
	complete := func(state, scope string) error { return m.service.CompleteWoo(ctx, state, scope, "ck_test", "cs_test") }
	if complete(first, "read") == nil {
		t.Fatal("expired state")
	}
	state := begin()
	if complete(first, "read") == nil || complete("", "read") == nil || complete(state, "read_write") == nil || len(m.site.Requests()) != 0 {
		t.Fatal("invalid approval reached source")
	}
	if err := complete(state, "read"); err != nil {
		t.Fatal(err)
	}
	if complete(state, "read") == nil {
		t.Fatal("replay")
	}
	connected := m.must(m.service.CurrentSession(ctx, m.actor.StoreID))
	raw, _ := json.Marshal(connected)
	if connected.State != SessionConnected || strings.Contains(string(raw), "cs_test") || strings.Contains(string(raw), state) {
		t.Fatal("secret leak or not connected")
	}
}

func TestWooPublicMetadataAndBoundaries(t *testing.T) {
	var site *httptest.Server
	site = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("credentials sent to public route")
		}
		switch r.URL.Path {
		case "/blog/wp-sitemap.xml":
			fmt.Fprintf(w, "<sitemapindex><sitemap><loc>%s/blog/products.xml</loc></sitemap><sitemap><loc>%s/private.xml</loc></sitemap></sitemapindex>", site.URL, site.URL)
		case "/blog/products.xml":
			fmt.Fprintf(w, "<urlset><url><loc>%s/blog/item/</loc></url><url><loc>https://wrong.test/blog/post</loc></url></urlset>", site.URL)
		case "/blog/sitemap.xml", "/blog/sitemap_index.xml":
			t.Error("should not guess other sitemap names after finding a usable index")
			w.WriteHeader(404)
		case "/blog/item/":
			fmt.Fprint(w, `<head><title>Tea &amp; Honey</title><meta property="og:description" content="Wild mint"><meta name="robots" content="noindex"><link rel="canonical" href="https://other.test/"><link rel="alternate" hreflang="fr"></head>`)
		default:
			t.Error("unexpected request", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer site.Close()
	m := sourceReader{base: site.URL + "/blog", http: site.Client(), woo: wooKeys{site.URL + "/blog", "ck_test", "cs_test"}}
	for _, u := range []string{site.URL + "/private", site.URL + "/blog/%2e%2e/secret", site.URL + "/blog/item/?token=secret", "https://wrong.test/blog/item/"} {
		if m.publicPath(u) != "" {
			t.Error(u)
		}
	}
	urls := m.sitemap(t.Context())
	if len(urls) != 1 || !urls["/blog/item/"] {
		t.Fatal(urls)
	}
	row := wooRow{"id": int64(11), "path": "/blog/item/", "post_status": "publish"}
	if err := m.enrichWoo(t.Context(), "products", []wooRow{row}); err != nil {
		t.Fatal(err)
	}
	seo := row["seo"].(map[string]string)
	if seo["title"] != "Tea & Honey" || seo["description"] != "Wild mint" || row["post_status"] != "draft" || row["custom_canonical"] != true || row["language_links"] != true {
		t.Fatal(row)
	}
}

func TestWooProtectedProductAndCurrency(t *testing.T) {
	m := newMigration(t, 0)
	s := m.connected()
	m.site.Refuse(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"id":"woocommerce_currency","value":"EUR"}`)
	})
	if _, err := m.service.StartWrite(t.Context(), m.actor, s.ID, s.Revision); !errors.Is(err, ErrCurrencyMismatch) {
		t.Fatal(err)
	}
	reader := sourceReader{base: m.site.URL}
	row, err := reader.wooItem(t.Context(), "products", 0, 0, json.RawMessage(`{"id":1,"name":"Hidden","type":"simple","post_password":"sensitive","status":"publish"}`))
	raw, _ := json.Marshal(row)
	if err != nil || row["skip"] != "protected_content" || strings.Contains(string(raw), "sensitive") {
		t.Fatal("protected product exposed")
	}
}
