package storefront

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/modules/sites"
)

// A page request on a domain that is neither the primary nor serving a market goes to the same path
// and query on the primary (custom-domains.md "Primary domain"), also when it reaches the origin
// without the edge.
func TestNonPrimaryHostRedirects(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `UPDATE stores SET edge_paused=false WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO domains(host,kind) VALUES('store.platform.test','platform'),('shop.test','custom'),('eu.shop.test','custom')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE domains SET serves_market=true WHERE host='eu.shop.test'`); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(Deps{Secure: true, PreviewDomain: "preview.test", Sites: sites.New(sites.Deps{DB: db})})
	request := func(method, host, target string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, nil)
		r.Host = host
		w := httptest.NewRecorder()
		if method == "POST" {
			r.Header.Set("Origin", "https://"+host)
			h.pagePost(w, r)
		} else {
			h.page(w, r)
		}
		return w
	}
	w := request("GET", "shop.test", "/products/hat?variant=2")
	if w.Header().Get("Cache-Control") != "no-store" || w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "https://store.platform.test/products/hat?variant=2" {
		t.Fatalf("GET %d %q", w.Code, w.Header().Get("Location"))
	}
	w = request("POST", "shop.test", "/account/login")
	if w.Code != http.StatusPermanentRedirect || w.Header().Get("Location") != "https://store.platform.test/account/login" {
		t.Fatalf("POST %d %q", w.Code, w.Header().Get("Location"))
	}
	for _, host := range []string{"store.platform.test", "eu.shop.test"} {
		if site, err := h.deps.Sites.Host(ctx, host); err != nil || site.Redirect != "" {
			t.Errorf("%s redirects to %q: %v", host, site.Redirect, err)
		}
	}
}

// Switching the primary domain while the store runs (custom-domains.md "Primary domain"): the new
// primary serves at once, the former primary and every other alias redirect to it, a market's
// domain keeps serving, and switching back reverses it. Canonical links, the sitemap and shop.url
// are built from the request's origin, which is then the primary domain.
func TestPrimaryDomainSwitchRedirects(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `UPDATE stores SET edge_paused=false WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO domains(host,kind,serves_market) VALUES('store.platform.test','platform',false),('www.shop.test','custom',false),('shop.test','custom',false),('eu.shop.test','custom',true)`); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(Deps{Secure: true, PreviewDomain: "preview.test", Sites: sites.New(sites.Deps{DB: db})})
	primary := func(host string) {
		t.Helper()
		for _, statement := range []string{`UPDATE domains SET is_primary=false WHERE is_primary`, `UPDATE domains SET is_primary=true WHERE host='` + host + `'`} {
			if _, err := db.Exec(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
	}
	check := func(want string) {
		t.Helper()
		for _, host := range []string{"store.platform.test", "www.shop.test", "shop.test", "eu.shop.test"} {
			r := httptest.NewRequest("GET", "/collections/all?page=2", nil)
			r.Host = host
			site, err := h.deps.Sites.Host(ctx, host)
			if err != nil {
				t.Fatal(host, err)
			}
			if host == want || host == "eu.shop.test" {
				if site.Redirect != "" || h.origin(r) != "https://"+host {
					t.Errorf("primary %s: %s redirects to %q, origin %s", want, host, site.Redirect, h.origin(r))
				}
				continue
			}
			w := httptest.NewRecorder()
			h.page(w, r)
			if w.Header().Get("Cache-Control") != "no-store" || w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "https://"+want+"/collections/all?page=2" {
				t.Errorf("primary %s: %s answered %d %q", want, host, w.Code, w.Header().Get("Location"))
			}
		}
	}
	check("store.platform.test")
	primary("www.shop.test")
	check("www.shop.test")
	primary("store.platform.test")
	check("store.platform.test")
}
