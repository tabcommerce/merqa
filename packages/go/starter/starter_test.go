package starter_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/starter"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/refs"
	"tabcommerce.io/themeproto/rendertest"
	"tabcommerce.io/themeproto/settings"
	"tabcommerce.io/themeproto/values"
)

func reader(t *testing.T) (themeproto.Reader, []string) {
	t.Helper()
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	paths, err := starter.Paths()
	if err != nil {
		t.Fatal(err)
	}
	var manifest []themedev.Entry
	var runtimePaths []string
	for _, path := range paths {
		entry, e := themedev.Describe(path, files[path])
		if e != nil {
			t.Fatalf("%s: %v", path, e)
		}
		manifest = append(manifest, entry)
		if entry.Kind == themedev.Development {
			delete(files, path)
		} else {
			runtimePaths = append(runtimePaths, path)
		}
	}
	if _, e := themedev.Digest(manifest); e != nil {
		t.Fatal(e)
	}
	return themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: files}, runtimePaths
}

// Keep one verified executable per test. A test may render hundreds of
// variations, and rendertest owns the executable through t.TempDir.
var testWorkers sync.Map // *testing.T -> *rendertest.Pool

func workerContext(t *testing.T) context.Context {
	t.Helper()
	cached, ok := testWorkers.Load(t)
	if !ok {
		cached = rendertest.New(t)
		testWorkers.Store(t, cached)
		t.Cleanup(func() { testWorkers.Delete(t) })
	}
	return client.WithExecutor(t.Context(), cached.(*rendertest.Pool).Run)
}

func validateTheme(t *testing.T, r themeproto.Reader, paths []string) []themeproto.Issue {
	t.Helper()
	issues, err := client.Validate(workerContext(t), r, paths)
	if err != nil {
		t.Fatal(err)
	}
	return issues
}

// The starter must pass the same validation every save goes through.
func TestStarterPassesSaveValidation(t *testing.T) {
	r, paths := reader(t)
	issues := validateTheme(t, r, paths)
	// The worker receives asset URLs only. Validate the bytes locally.
	for _, p := range paths {
		if !themeproto.IsAsset(p) {
			continue
		}
		body, err := r.GetThemeFile(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		issues = append(issues, themeproto.ValidateAsset(p, body)...)
	}
	for _, issue := range issues {
		t.Errorf("%s%s: %s", issue.Path, issue.Pointer, issue.Message)
	}
}

func image(id string) values.Image {
	return values.Image{
		"id": id, "src": "https://media.example.com/" + id + ".jpg", "alt": "Alt " + id,
		"width": 1600, "height": 1200, "aspect_ratio": 1600.0 / 1200.0,
		"variants": []interface{}{
			map[string]interface{}{"src": "https://media.example.com/" + id + "-300x225.jpg", "width": 300, "height": 225},
			map[string]interface{}{"src": "https://media.example.com/" + id + "-768x576.jpg", "width": 768, "height": 576},
		},
	}
}

func product(id, title string) map[string]interface{} {
	variant := map[string]interface{}{"id": id, "title": "Default", "price": 2700, "compare_at_price": 3200, "available": true, "options": []interface{}{}}
	return map[string]interface{}{
		"id": id, "title": title, "handle": strings.ToLower(title), "url": "/product/" + strings.ToLower(title) + "/",
		"description": "<p>Soft cotton.</p>", "price": 2700, "price_min": 2700, "price_max": 2700, "price_varies": false,
		"compare_at_price_min": 3200, "on_sale": true, "available": true,
		"featured_image": image("p" + id), "images": []interface{}{image("p" + id), image("q" + id)},
		"variants": []interface{}{variant}, "selected_or_first_available_variant": variant,
		"has_only_default_variant": true, "options_with_values": []interface{}{}, "related": []interface{}{},
	}
}

func bindings() values.Bindings {
	tee := product("10", "Tee")
	collection := map[string]interface{}{
		"id": "15", "title": "Shirts", "handle": "shirts", "url": "/collections/shirts/",
		"description": "", "products": []interface{}{tee}, "products_count": 1,
		"pagination": map[string]interface{}{"pages": 1, "current_page": 1},
	}
	return values.Bindings{
		"shop":       map[string]interface{}{"name": "Demo & Co", "currency": "USD", "money_format": "${{amount}}", "currency_decimals": 2, "locale": "en"},
		"routes":     map[string]interface{}{"root_url": "/", "all_products_url": "/shop/", "cart_url": "/cart/"},
		"request":    map[string]interface{}{"path": "/", "host": "demo.example.com"},
		"product":    tee,
		"collection": collection,
		"page":       map[string]interface{}{"id": "2", "title": "About", "content": "<p>About us.</p>"},
		"article":    article(true),
		"blog": map[string]interface{}{
			"id": "7", "title": "Journal", "url": "/journal/", "articles_count": 2,
			"articles":   []interface{}{article(false), article(false)},
			"pagination": map[string]interface{}{"current_page": 1, "pages": 2, "next_url": "/journal/page/2/"},
		},
		refs.ResourcesBinding: map[string]interface{}{
			"collection:15": collection,
			"image:7":       image("hero"),
		},
	}
}

func TestStarterTemplatesRender(t *testing.T) {
	r, _ := reader(t)
	for _, name := range []string{"index", "product", "collection", "page", "blog", "article", "404"} {
		out, err := client.RenderPage(workerContext(t), r, name, bindings())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		html := string(out)
		for _, want := range []string{`data-merqa-section-id="header"`, `Demo &amp; Co`, `data-merqa-section-group="footer-group"`} {
			if !strings.Contains(html, want) {
				t.Errorf("%s: missing %q", name, want)
			}
		}
		if strings.Contains(html, "translation missing") || strings.Contains(html, "Liquid error") {
			t.Errorf("%s: rendered an error marker", name)
		}
	}
}

// A saved {kind, id} reference renders as the page-data drop; the same
// reference is what Prepare reports to the host.
func TestStarterResolvesSavedReferences(t *testing.T) {
	base, _ := reader(t)
	r := themeproto.OverlayReader{Base: base, Files: map[string][]byte{
		"templates/index.json": []byte(`{"sections":{
			"hero":{"type":"hero","settings":{"image":{"kind":"image","id":"7"}}},
			"featured":{"type":"featured-collection","settings":{"collection":{"kind":"collection","id":"15"}}}
		},"order":["hero","featured"]}`),
	}}
	prepared, err := client.Prepare(workerContext(t), r, "index", nil)
	if err != nil {
		t.Fatal(err)
	}
	foundRefs := prepared.Refs
	if len(foundRefs) != 2 || foundRefs[0] != (refs.Ref{Kind: "collection", ID: "15"}) || foundRefs[1] != (refs.Ref{Kind: "image", ID: "7"}) {
		t.Fatalf("refs = %+v", foundRefs)
	}
	out, err := client.RenderPage(workerContext(t), r, "index", bindings())
	if err != nil {
		t.Fatal(err)
	}
	html := string(out)
	for _, want := range []string{
		`href="/product/tee/"`,
		`https://media.example.com/hero-768x576.jpg 768w`,
		`fetchpriority="high"`,
		`$27.00`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func article(full bool) map[string]interface{} {
	out := map[string]interface{}{
		"id": "41", "title": "Hello world", "url": "/hello-world/", "excerpt": "First words.",
		"published_at": "2026-10-18T01:30:00+02:00", "author": "Ada", "image": image("cover"),
	}
	if full {
		out["content"] = "<p>The whole story.</p>"
	}
	return out
}

// Post dates print in the site's timezone, as Bridge sends them.
func TestStarterBlogTemplates(t *testing.T) {
	r, _ := reader(t)
	render := func(name string) string {
		out, err := client.RenderPage(workerContext(t), r, name, bindings())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return string(out)
	}
	blog := render("blog")
	for _, want := range []string{"Journal", `href="/hello-world/"`, "First words.", "October 18, 2026", `href="/journal/page/2/"`, "Older posts"} {
		if !strings.Contains(blog, want) {
			t.Errorf("blog lacks %q", want)
		}
	}
	post := render("article")
	for _, want := range []string{"Hello world", "<p>The whole story.</p>", "October 18, 2026", "By Ada"} {
		if !strings.Contains(post, want) {
			t.Errorf("article lacks %q", want)
		}
	}
}

// Every theme translation covers the same keys as the default, and a page in
// a market language renders its translations, direction and selectors.
func TestStarterLocalizesPerMarketLanguage(t *testing.T) {
	r, _ := reader(t)
	ctx := context.Background()
	base, err := settings.LoadLocale(ctx, r, "en")
	if err != nil {
		t.Fatal(err)
	}
	files, err := r.ListFiles(ctx, "locales/")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if settings.IsSchemaLocale(f) {
			continue
		}
		code := strings.TrimSuffix(strings.TrimPrefix(f, "locales/"), ".json")
		if strings.HasSuffix(code, ".default") {
			continue
		}
		body, _ := r.GetThemeFile(ctx, f)
		var tree map[string]interface{}
		if err := json.Unmarshal(body, &tree); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		got := map[string]bool{}
		flatKeys("", tree, got)
		for key := range base {
			if !got[key] {
				t.Errorf("%s lacks %s", f, key)
			}
		}
	}

	b := bindings()
	b["localization"] = map[string]interface{}{
		"language": map[string]interface{}{"iso_code": "ar", "locale": "ar", "name": "العربية", "dir": "rtl"},
		"market":   map[string]interface{}{"id": "gcc", "name": "Gulf", "currency": "AED"},
		"available_languages": []interface{}{
			map[string]interface{}{"iso_code": "ar", "name": "العربية", "url": "/gcc/", "current": true},
			map[string]interface{}{"iso_code": "en", "name": "English", "url": "/gcc/en/", "current": false},
		},
		"available_markets": []interface{}{
			map[string]interface{}{"id": "us", "name": "United States", "currency": "USD", "url": "/", "current": false},
			map[string]interface{}{"id": "gcc", "name": "Gulf", "currency": "AED", "url": "/gcc/", "current": true},
		},
	}
	out, err := client.RenderPage(workerContext(t), r, "product", b, client.Options{Locale: "ar"})
	if err != nil {
		t.Fatal(err)
	}
	html := string(out)
	for _, want := range []string{`lang="ar" dir="rtl"`, "أضف إلى السلة", `href="/gcc/en/" lang="en"`, `United States · USD`, ": Gulf, </span>AED"} {
		if !strings.Contains(html, want) {
			t.Errorf("Arabic product page lacks %q", want)
		}
	}
	plain, err := client.RenderPage(workerContext(t), r, "product", bindings())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), `class="localization"`) || !strings.Contains(string(plain), `dir="ltr"`) {
		t.Error("a store without markets shows no selectors and stays left to right")
	}
}

func flatKeys(prefix string, node map[string]interface{}, out map[string]bool) {
	for k, v := range node {
		if child, ok := v.(map[string]interface{}); ok {
			flatKeys(prefix+k+".", child, out)
		} else {
			out[prefix+k] = true
		}
	}
}

// The account center is the platform's (customer-account-pages.md): the
// starter ships no customers/* template but the wishlist and no customers/app
// takeover, and keeps the customer.* strings the account center reads.
func TestStarterLeavesAccountsToThePlatform(t *testing.T) {
	r, paths := reader(t)
	for _, name := range paths {
		if strings.HasPrefix(name, "templates/customers/") && name != "templates/customers/wishlist.json" {
			t.Errorf("the starter ships %s; account pages are the platform's", name)
		}
	}
	for _, locale := range []string{"en.default", "fr", "de", "es", "ja", "ar", "nl", "pl", "it", "pt", "sv", "da", "nb", "fi", "cs"} {
		raw, err := r.GetThemeFile(context.Background(), "locales/"+locale+".json")
		if err != nil {
			t.Fatal(err)
		}
		var l struct {
			Customer map[string]map[string]string `json:"customer"`
		}
		if err := json.Unmarshal(raw, &l); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"signin.title", "signin.code_text", "account.greeting", "order.request_return", "addresses.save", "profile.email_change", "account.continue_shopping", "order.write_review", "order.edit_review", "order.bank_processing_title", "order.bank_processing_text", "order.disputed_title", "order.disputed_text", "order.transfer_reference", "order.copy_label"} {
			group, name, _ := strings.Cut(key, ".")
			if l.Customer[group][name] == "" {
				t.Errorf("%s: customer.%s missing", locale, key)
			}
		}
	}
}

// Render the contract's product references through the actual theme engine in
// every starter locale. Layout, classes and labels are covered by the walkthrough.
func TestStarterWishlistTemplate(t *testing.T) {
	r, _ := reader(t)
	for _, locale := range []string{"en", "fr", "de", "es", "ja", "ar", "nl", "pl", "it", "pt", "sv", "da", "nb", "fi", "cs"} {
		for _, signedIn := range []bool{false, true} {
			b := bindings()
			b["wishlist"] = map[string]interface{}{"signed_in": signedIn, "products": []interface{}{product("10", "Tee"), product("11", "Cap")}, "count": 2}
			out, err := client.RenderPage(workerContext(t), r, "customers/wishlist", b, client.Options{Locale: locale})
			if err != nil {
				t.Fatalf("%s signed_in=%v: %v", locale, signedIn, err)
			}
			html := string(out)
			first, second := strings.Index(html, `href="/product/tee/"`), strings.Index(html, `href="/product/cap/"`)
			if first < 0 || second < first {
				t.Errorf("%s: wishlist did not preserve product reference order", locale)
			}
			if strings.Contains(html, "translation missing") || strings.Contains(html, "Liquid error") {
				t.Errorf("%s: rendered an error marker", locale)
			}
		}
	}
}

func TestStarterCheckoutSurfaces(t *testing.T) {
	r, _ := reader(t)
	layout, err := settings.LoadCheckoutLayout(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	b := layout.Branding
	if b.Checkout.Main.Background != "#ffffff" || b.Checkout.OrderSummary.Background != "#fafafa" {
		t.Errorf("expected a white form and neutral summary, got %+v", b.Checkout)
	}
	if b.CornerRadius == nil || *b.CornerRadius != 8 {
		t.Error("expected 8px checkout controls")
	}
}

// Name and Version label the starter's releases in the theme library; they
// must say what theme_info says.
func TestStarterInfoMatchesThemeInfo(t *testing.T) {
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	var groups []map[string]interface{}
	if err := json.Unmarshal(files["config/settings_schema.json"], &groups); err != nil {
		t.Fatal(err)
	}
	if len(groups) == 0 || groups[0]["name"] != "theme_info" {
		t.Fatal("settings_schema.json does not start with theme_info")
	}
	if groups[0]["theme_name"] != starter.Name || groups[0]["theme_version"] != starter.Version {
		t.Fatalf("theme_info %v/%v, starter %s/%s", groups[0]["theme_name"], groups[0]["theme_version"], starter.Name, starter.Version)
	}
}

// Every starter build that differs in its files ships under a new version:
// releases.json lists each release, newest last, and the embedded files must
// be its last entry. When this fails after editing the starter, bump
// starter.Version and theme_info.theme_version, then append the new entry.
func TestStarterReleaseIsRecorded(t *testing.T) {
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile("releases.json")
	if err != nil {
		t.Fatal(err)
	}
	var releases []struct {
		Version string `json:"version"`
		Digest  string `json:"digest"`
	}
	if err := json.Unmarshal(body, &releases); err != nil {
		t.Fatal(err)
	}
	versions, digests := map[string]bool{}, map[string]bool{}
	for _, r := range releases {
		if versions[r.Version] || digests[r.Digest] {
			t.Fatalf("release %s %s is listed twice", r.Version, r.Digest)
		}
		versions[r.Version], digests[r.Digest] = true, true
	}
	want := hex.EncodeToString(starter.Digest(files))
	if len(releases) == 0 || releases[len(releases)-1].Version != starter.Version || releases[len(releases)-1].Digest != want {
		t.Fatalf("the starter's files changed or its version did not: append {\"version\": <new version>, \"digest\": %q} to releases.json and set starter.Version and theme_info.theme_version to it", want)
	}
}

// Derived themes use a fingerprint of protected files, separate from the full release digest.
func TestBaseSyncManifest(t *testing.T) {
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	const path = "docs/theme-development/sync.md"
	_, block, ok := strings.Cut(string(files[path]), "```json\n")
	if !ok {
		t.Fatalf("missing JSON in %s", path)
	}
	body, _, _ := strings.Cut(block, "\n```")
	var manifest struct {
		Version, Fingerprint string
		Bytes                []string
		Contracts, Regions   map[string]json.RawMessage
	}
	if err := json.Unmarshal([]byte(body), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Version != starter.Version {
		t.Errorf("%s version %s, want %s", path, manifest.Version, starter.Version)
	}
	protected := map[string]bool{}
	for _, name := range manifest.Bytes {
		protected[name] = true
	}
	for name := range manifest.Contracts {
		protected[name] = true
	}
	for name := range manifest.Regions {
		protected[name] = true
	}
	for name := range files {
		if strings.HasPrefix(name, "locales/") && strings.HasSuffix(name, ".json") {
			protected[name] = true
		}
	}
	var names []string
	for name := range protected {
		names = append(names, name)
	}
	sort.Strings(names)
	hash := sha256.New()
	for _, name := range names {
		data, ok := files[name]
		if !ok {
			t.Fatalf("missing protected file %s", name)
		}
		fmt.Fprintf(hash, "%s\x00%x\n", name, sha256.Sum256(data))
	}
	if want := hex.EncodeToString(hash.Sum(nil)); manifest.Fingerprint != want {
		t.Errorf("review protected files and update %s fingerprint to %s", path, want)
	}
}

// The home sections an initial theme uses: featured products picked by
// reference, collections and a blog's latest articles. Unresolved
// references are left out; an empty section shows placeholders.
func TestStarterHomeSections(t *testing.T) {
	base, _ := reader(t)
	r := themeproto.OverlayReader{Base: base, Files: map[string][]byte{
		"templates/index.json": []byte(`{"sections":{
			"best":{"type":"featured-collection","settings":{"collection":{"kind":"collection","id":"15"},"max_products":4},"blocks":{"header":{"type":"_section-header","static":true,"blocks":{"h":{"type":"heading","settings":{"heading":"Bestsellers"}},"all":{"type":"button","settings":{"label":"View all","style":"link"}}},"block_order":["h","all"]}}},
			"cats":{"type":"collection-list","blocks":{"header":{"type":"_section-header","static":true,"blocks":{"h":{"type":"heading","settings":{"heading":"Shop by category"}}},"block_order":["h"]},"c1":{"type":"_collection-card","settings":{"collection":{"kind":"collection","id":"5"}}},"c2":{"type":"_collection-card","settings":{"collection":{"kind":"collection","id":"404"}}}},"block_order":["c1","c2"]},
			"news":{"type":"featured-blog","settings":{"blog":{"kind":"blog","id":"9"}},"blocks":{"header":{"type":"_section-header","static":true,"blocks":{"h":{"type":"heading","settings":{"heading":"From the journal"}},"all":{"type":"button","settings":{"label":"View all","style":"link"}}},"block_order":["h","all"]}}},
			"none":{"type":"collection-list","blocks":{"header":{"type":"_section-header","static":true,"blocks":{"h":{"type":"heading","settings":{"heading":"Empty"}}},"block_order":["h"]},"e1":{"type":"_collection-card","settings":{"title":"Example category"}}},"block_order":["e1"]}
		},"order":["best","cats","news","none"]}`),
	}}
	prepared, err := client.Prepare(workerContext(t), r, "index", nil)
	if err != nil {
		t.Fatal(err)
	}
	foundRefs := prepared.Refs
	kinds := map[string]int{}
	for _, ref := range foundRefs {
		kinds[ref.Kind]++
	}
	if kinds["collection"] != 3 || kinds["blog"] != 1 {
		t.Fatalf("refs = %+v", foundRefs)
	}
	b := bindings()
	// The home page has no page collection, so a card without its own collection has no closest.collection either.
	delete(b, "collection")
	shirts := b[refs.ResourcesBinding].(map[string]interface{})["collection:15"]
	b[refs.ResourcesBinding] = map[string]interface{}{
		"collection:15": shirts,
		"collection:5":  map[string]interface{}{"id": "5", "title": "Lamps", "url": "/collections/lamps/", "image": image("lamps"), "products_count": 12},
		"blog:9":        map[string]interface{}{"id": "9", "title": "Journal", "url": "/journal/", "articles": []interface{}{article(false)}},
	}
	out, err := client.RenderPage(workerContext(t), r, "index", b)
	if err != nil {
		t.Fatal(err)
	}
	html := string(out)
	for _, want := range []string{"Bestsellers", `href="/product/tee/"`, "Shop by category", `href="/collections/lamps/"`, "Lamps",
		"From the journal", `href="/hello-world/"`, `href="/journal/"`} {
		if !strings.Contains(html, want) {
			t.Errorf("home lacks %q", want)
		}
	}
	// N-8 (s6 regression): a card that names no collection or link is a sample. Drawn, it opened the full
	// catalog under a made-up name; a list of only such cards is left out with its heading.
	for _, unwanted := range []string{"Example category", ">Empty<"} {
		if strings.Contains(html, unwanted) {
			t.Errorf("home shows the sample %q", unwanted)
		}
	}
	best := html[strings.Index(html, "Bestsellers"):strings.Index(html, "Shop by category")]
	if strings.Count(best, "<li>") != 1 {
		t.Errorf("featured collection: the collection's one product, no placeholders; got %d cards", strings.Count(best, "<li>"))
	}
	if !strings.Contains(best, `href="/collections/shirts/"`) {
		t.Error("a header button without a link opens the section's collection")
	}
	if strings.Contains(html, "translation missing") || strings.Contains(html, "Liquid error") {
		t.Errorf("home rendered an error marker")
	}
}

// Promotions retain their existing data attributes as theme integration hooks
// (packages/contracts/analytics.md): id, name and creative, escaped.
func TestStarterPromotionMarkers(t *testing.T) {
	base, _ := reader(t)
	r := themeproto.OverlayReader{Base: base, Files: map[string][]byte{
		"templates/index.json": []byte(`{"sections":{
			"hero1":{"type":"hero","blocks":{"h1":{"type":"heading","settings":{"heading":"Autumn \"sale\" <b>"}}},"block_order":["h1"]},
			"note":{"type":"announcement-bar","blocks":{"a1":{"type":"_announcement","settings":{"text":"Free shipping","link":"/shop/"}}},"block_order":["a1"]},
			"story":{"type":"image-with-text","blocks":{"h2":{"type":"heading","settings":{"heading":"Our studio"}}},"block_order":["h2"]},
			"slides":{"type":"slideshow","blocks":{"s2":{"type":"_slide","blocks":{"h3":{"type":"heading","settings":{"heading":"Spring edit"}}},"block_order":["h3"]}},"block_order":["s2"]},
			"cols":{"type":"collection-list","blocks":{"c1":{"type":"_collection-card","settings":{"collection":{"kind":"collection","id":"15"}}}},"block_order":["c1"]},
			"grid":{"type":"media-grid","blocks":{"t1":{"type":"_media-tile","blocks":{"h4":{"type":"heading","settings":{"heading":"Lighting"}}},"block_order":["h4"]}},"block_order":["t1"]}
		},"order":["hero1","note","story","slides","cols","grid"]}`),
	}}
	out, err := client.RenderPage(workerContext(t), r, "index", bindings())
	if err != nil {
		t.Fatal(err)
	}
	html := string(out)
	for _, want := range []string{
		`data-merqa-promotion-id="hero1" data-merqa-promotion-name="Autumn &#34;sale&#34; &lt;b&gt;" data-merqa-promotion-creative="hero"`,
		`data-merqa-promotion-id="note-a1" data-merqa-promotion-name="Free shipping" data-merqa-promotion-creative="announcement-bar"`,
		`data-merqa-promotion-id="story" data-merqa-promotion-name="Our studio" data-merqa-promotion-creative="image-with-text"`,
		`data-merqa-promotion-id="slides-s2" data-merqa-promotion-name="Spring edit" data-merqa-promotion-creative="slideshow"`,
		`data-merqa-promotion-id="cols-c1" data-merqa-promotion-name="Shirts" data-merqa-promotion-creative="collection-card"`,
		`data-merqa-promotion-id="grid-t1" data-merqa-promotion-name="Lighting" data-merqa-promotion-creative="media-grid"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("home lacks %s", want)
		}
	}
}

// Product recommendations is one section (Horizon's product-recommendations):
// recommendation_type picks product.related or product.complementary, the
// merchant's product count is the only limit, and no data hides the section.
func TestStarterProductRecommendations(t *testing.T) {
	section := func(id, kind string, count int) string {
		return `"` + id + `":{"type":"product-recommendations","settings":{"recommendation_type":"` + kind + `","max_products":` + strconv.Itoa(count) + `},
			"blocks":{"header":{"type":"_section-header","static":true,"blocks":{"h":{"type":"heading","settings":{"heading":"Heading ` + id + `"}}},"block_order":["h"]}}}`
	}
	files := map[string][]byte{"templates/product.json": []byte(`{"sections":{` + section("rel", "related", 5) + `,` + section("comp", "complementary", 2) + `},"order":["rel","comp"]}`)}
	b := bindings()
	var related, complementary []interface{}
	for i := 1; i <= 6; i++ {
		related = append(related, product(strconv.Itoa(100+i), "Rel"+strconv.Itoa(i)))
		complementary = append(complementary, product(strconv.Itoa(200+i), "Comp"+strconv.Itoa(i)))
	}
	b["product"].(map[string]interface{})["related"] = related
	b["product"].(map[string]interface{})["complementary"] = complementary
	html := renderWith(t, files, "product", b)
	rel, comp := between(html, "Heading rel", "Heading comp"), html[strings.Index(html, "Heading comp"):]
	if n := strings.Count(rel, `data-discovery-group="related"`); n != 5 || strings.Contains(rel, "/product/rel6/") || strings.Contains(rel, "comp1") {
		t.Errorf("related: %d cards, want the first 5 related products", n)
	}
	if n := strings.Count(comp, `data-discovery-group="complementary"`); n != 2 || !strings.Contains(comp, `href="/product/comp2/"`) || strings.Contains(comp, "/product/comp3/") {
		t.Errorf("complementary: %d cards, want the first 2 complementary products", n)
	}
	b["product"].(map[string]interface{})["complementary"] = []interface{}{}
	if html := renderWith(t, files, "product", b); strings.Contains(html, "Heading comp") || !strings.Contains(html, "Heading rel") {
		t.Error("a product without complementary products shows that section")
	}
}

// The comparison table's columns and rows are blocks: any number of columns,
// each row's values matched to the columns in order.
func TestStarterComparisonTableBlocks(t *testing.T) {
	b := bindings()
	b[refs.ResourcesBinding].(map[string]interface{})["product:10"] = product("10", "Tee")
	html := renderWith(t, map[string][]byte{"templates/index.json": []byte(`{"sections":{"cmp":{"type":"comparison-table","blocks":{
		"a":{"type":"column","settings":{"title":"Basic"}},
		"b":{"type":"column","settings":{"product":{"kind":"product","id":"10"}}},
		"c":{"type":"column","settings":{"title":"Pro"}},
		"r1":{"type":"row","settings":{"label":"Warranty","values":"1 year\r\n2 years\r\n5 years"}},
		"r2":{"type":"row","settings":{"label":"Returns","values":"no\nyes"}}
	},"block_order":["a","r1","b","r2","c"]}},"order":["cmp"]}`)}, "index", b)
	table := between(html, `<table class="compare-table">`, "</table>")
	head, body := between(table, "<thead>", "</thead>"), between(table, "<tbody>", "</tbody>")
	if strings.Count(head, `scope="col"`) != 3 || !strings.Contains(head, "Basic") || !strings.Contains(head, `href="/product/tee/"`) || !strings.Contains(head, "Pro") {
		t.Errorf("head: %s", head)
	}
	if strings.Index(head, "Basic") > strings.Index(head, "/product/tee/") || strings.Index(head, "/product/tee/") > strings.Index(head, "Pro") {
		t.Error("columns are not in block order")
	}
	warranty, returns := between(body, "Warranty", "</tr>"), between(body, "Returns", "</tr>")
	if strings.Count(warranty, "<td>") != 3 || !strings.Contains(warranty, "<td>5 years</td>") {
		t.Errorf("warranty row: %s", warranty)
	}
	if strings.Count(returns, "<td>") != 3 || !strings.Contains(returns, `aria-label="No"`) || !strings.Contains(returns, "icon") || !strings.Contains(returns, "<td></td>") {
		t.Errorf("returns row (missing value stays an empty cell): %s", returns)
	}
}

// The quick-view JSON is a presentation contract, not a separate product lookup.
func TestQuickViewPresentationUsesCurrentProductContext(t *testing.T) {
	r, _ := reader(t)
	b := bindings()
	p := b["product"].(map[string]interface{})
	p["title"] = `Tee </script><img src=x onerror=alert(1)>`
	b["shop"].(map[string]interface{})["currency"] = "JPY"
	b["shop"].(map[string]interface{})["currency_decimals"] = 0
	out, err := client.RenderPage(workerContext(t), r, "product", b)
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(out), `<script type="application/json" data-quick-product-json>`)
	if !ok {
		t.Fatal("quick-view presentation unavailable")
	}
	raw, _, _ := strings.Cut(rest, "</script>")
	var data struct {
		Title    string                   `json:"title"`
		Currency string                   `json:"currency"`
		Decimals int                      `json:"currency_decimals"`
		Variants []map[string]interface{} `json:"variants"`
		Selected string                   `json:"selected_variant_id"`
	}
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		t.Fatalf("unsafe or invalid product JSON: %v", err)
	}
	if data.Title != p["title"] || data.Currency != "JPY" || data.Decimals != 0 || len(data.Variants) != 1 || data.Selected != "10" {
		t.Fatalf("lost page context: %+v", data)
	}
}

func renderWith(t *testing.T, files map[string][]byte, template string, b values.Bindings) string {
	t.Helper()
	base, _ := reader(t)
	r := themeproto.OverlayReader{Base: base, Files: files}
	out, err := client.RenderPage(workerContext(t), r, template, b)
	if err != nil {
		t.Fatalf("%s: %v", template, err)
	}
	html := string(out)
	if strings.Contains(html, "translation missing") || strings.Contains(html, "Liquid error") {
		t.Fatalf("%s rendered an error marker", template)
	}
	return html
}

// D5: the layout prints a variable block per color scheme, the first scheme
// is the page default, and sections name their scheme on their root.
func TestStarterColorSchemesRender(t *testing.T) {
	files, _ := starter.Files()
	var data struct {
		Current struct {
			Schemes map[string]json.RawMessage `json:"color_schemes"`
		} `json:"current"`
	}
	if err := json.Unmarshal(files["config/settings_data.json"], &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Current.Schemes) < 4 {
		t.Fatalf("settings_data ships %d color schemes, want the 4 defaults", len(data.Current.Schemes))
	}
	html := renderWith(t, nil, "index", bindings())
	for id := range data.Current.Schemes {
		if !strings.Contains(html, `[data-scheme="`+id+`"]`) {
			t.Errorf("no variable block for scheme %s", id)
		}
	}
	if !strings.Contains(html, ":root,[data-scheme=") {
		t.Error("the first scheme is not the page default")
	}
	if strings.Count(html, ` data-scheme="`) < 3 {
		t.Error("home sections do not print data-scheme")
	}
	// A section that names a removed scheme still renders on the default scheme.
	gone := renderWith(t, map[string][]byte{"templates/index.json": []byte(`{"sections":{"a":{"type":"rich-text","settings":{"color_scheme":"removed"}}},"order":["a"]}`)}, "index", bindings())
	if !strings.Contains(gone, `data-scheme="removed"`) || strings.Contains(gone, `[data-scheme="removed"]`) {
		t.Error("a removed scheme reference should render and fall back to the :root scheme")
	}
}

// Without color_schemes configured, the first scheme uses schema defaults.
func TestStarterColorSchemesFallback(t *testing.T) {
	none := renderWith(t, map[string][]byte{"config/settings_data.json": []byte(`{"current":{}}`)}, "index", bindings())
	if !strings.Contains(between(none, ":root,[data-scheme=", "}"), "--merqa-canvas:#") {
		t.Error("without schemes the first scheme uses schema defaults")
	}
}

func between(s, start, end string) string {
	i := strings.Index(s, start)
	if i < 0 {
		return ""
	}
	rest := s[i:]
	if j := strings.Index(rest, end); j >= 0 {
		return rest[:j]
	}
	return rest
}

func TestDefaultSystemFonts(t *testing.T) {
	html := renderWith(t, nil, "index", bindings())
	for _, role := range []string{"body", "heading", "subheading", "accent"} {
		if !strings.Contains(html, "--merqa-font-"+role+":system-ui,") {
			t.Errorf("expected system font for %s", role)
		}
	}
	if strings.Contains(html, ".woff2") || strings.Contains(html, "@font-face") {
		t.Error("default theme downloads fonts")
	}
}

// D6: the theme's bundled families load from theme assets and only the body
// font's latin file is preloaded. Fonts are font_picker handles (Typography ›
// Fonts); a family the theme does not bundle is a font library family, which
// renders with its own stack (and, without a library, no file); an empty value
// uses the system stack. Each role prints its stack and the handle's weight.
func TestStarterFontsLoadFromAssets(t *testing.T) {
	settings := func(body, heading string) map[string][]byte {
		return map[string][]byte{"config/settings_data.json": []byte(`{"current":{"type_body_font":` + strconv.Quote(body) + `,"type_heading_font":` + strconv.Quote(heading) + `}}`)}
	}
	for _, tc := range []struct{ body, heading, preload, face, vars string }{
		{"inter_n4", "fraunces_n6", "inter-latin.woff2", "fraunces-latin.woff2", `--merqa-font-heading:"Fraunces", ui-serif, Georgia, "Times New Roman", serif;--merqa-font-heading-weight:600;`},
		{"barlow_n4", "instrument_sans_n7", "barlow-400-latin.woff2", "instrument-sans-latin.woff2", `--merqa-font-body:"Barlow", ui-sans-serif`},
		{"", "playfair_display_i4", "", "", `--merqa-font-heading:"Playfair Display", sans-serif;--merqa-font-heading-weight:400;--merqa-font-heading-style:italic;`},
		{"playfair_display_n4", "inter_n5", "", "inter-latin.woff2", `--merqa-font-body:"Playfair Display", sans-serif;`},
		{"sans-serif_n4", "inter_n5", "", "inter-latin.woff2", `--merqa-font-body:system-ui, -apple-system`},
	} {
		html := renderWith(t, settings(tc.body, tc.heading), "index", bindings())
		preloads := regexp.MustCompile(`<link rel="preload"[^>]*as="font"[^>]*>`).FindAllString(html, -1)
		if tc.preload == "" && len(preloads) != 0 || tc.preload != "" && (len(preloads) != 1 || !strings.Contains(preloads[0], tc.preload)) {
			t.Errorf("body %q: preloads %v, want only %q", tc.body, preloads, tc.preload)
		}
		if tc.face == "" && strings.Contains(html, "@font-face") {
			t.Error("empty body font should not load a file")
		}
		if tc.face != "" && (!strings.Contains(html, "@font-face") || !strings.Contains(html, tc.face)) {
			t.Errorf("body %q heading %q: no @font-face for %s", tc.body, tc.heading, tc.face)
		}
		if !strings.Contains(html, tc.vars) {
			t.Errorf("body %q heading %q: the variables lack %s", tc.body, tc.heading, tc.vars)
		}
		for _, src := range regexp.MustCompile(`url\(([^)]*)\)`).FindAllStringSubmatch(between(html, "@font-face", "</style>"), -1) {
			if !strings.Contains(src[1], "/assets/") && !strings.Contains(src[1], ".woff2") {
				t.Errorf("font source %s is not a theme asset", src[1])
			}
		}
	}
	files, _ := starter.Files()
	for path, body := range files {
		for _, host := range []string{"fonts.googleapis.com", "fonts.gstatic.com", "use.typekit.net", "fonts.bunny.net", "rsms.me"} {
			if strings.Contains(string(body), host) && !strings.HasSuffix(path, ".md") {
				t.Errorf("%s references the font service %s", path, host)
			}
		}
	}
	for _, name := range []string{"barlow-400", "barlow-700", "geist", "inter", "instrument-sans", "fraunces", "newsreader"} {
		for _, subset := range []string{"latin", "latin-ext"} {
			if _, ok := files["assets/"+name+"-"+subset+".woff2"]; !ok {
				t.Errorf("missing assets/%s-%s.woff2", name, subset)
			}
		}
	}
	if !strings.Contains(string(files["assets/fonts-OFL.txt"]), "SIL OPEN FONT LICENSE") {
		t.Error("assets/fonts-OFL.txt lacks the OFL text")
	}
}

// Every locale carries exactly the default locale's keys, in both directions,
// apart from the plural forms a language needs beyond one/other (Polish few
// and many; locales_test.go).
func TestStarterLocalesHaveSameKeys(t *testing.T) {
	files, _ := starter.Files()
	keys := func(path string) map[string]bool {
		var tree map[string]interface{}
		if err := json.Unmarshal(files[path], &tree); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		out := map[string]bool{}
		flatKeys("", tree, out)
		return out
	}
	base := keys("locales/en.default.json")
	count := 0
	for path := range files {
		if !strings.HasPrefix(path, "locales/") || path == "locales/en.default.json" || settings.IsSchemaLocale(path) {
			continue
		}
		count++
		got := keys(path)
		for k := range base {
			if !got[k] {
				t.Errorf("%s lacks %s", path, k)
			}
		}
		for k := range got {
			if !base[k] && !pluralExtra(k, base) {
				t.Errorf("%s has %s, which the default locale lacks", path, k)
			}
		}
	}
	// zh-CN joined for S6 (D5): a Chinese store read the whole storefront in English.
	if count != 15 {
		t.Errorf("%d translations, want 15 besides English", count)
	}
}

// Theme code loads nothing from third-party origins: scripts, styles, fonts
// and fetches stay on the store's origin and the theme's assets. Merchant
// content and setting values (social links) are data, not theme code.
func TestStarterHasNoExternalOrigins(t *testing.T) {
	files, _ := starter.Files()
	schema := regexp.MustCompile(`(?s)\{%-?\s*schema\s*-?%\}.*?\{%-?\s*endschema\s*-?%\}`)
	comment := regexp.MustCompile(`(?s)/\*.*?\*/`)
	external := regexp.MustCompile(`(?i)(?:\b(?:src|href|srcset|poster|action|data)\s*=\s*["']\s*(?:https?:)?//|url\(\s*["']?\s*(?:https?:)?//|@import\s+(?:url\()?\s*["']?(?:https?:)?//|\b(?:fetch|import)\(\s*["'\x60](?:https?:)?//)`)
	for path, body := range files {
		if !(strings.HasPrefix(path, "layout/") || strings.HasPrefix(path, "snippets/") || strings.HasPrefix(path, "sections/") || strings.HasPrefix(path, "blocks/") ||
			(strings.HasPrefix(path, "assets/") && (strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".css")))) {
			continue
		}
		code := comment.ReplaceAllString(schema.ReplaceAllString(string(body), ""), "")
		if m := external.FindString(code); m != "" {
			t.Errorf("%s loads from another origin: %s", path, m)
		}
	}
}

// D8: custom-section composes nested theme blocks; heading tag and visual
// size are independent; every block preset passes save validation.
func TestStarterThemeBlocksCompose(t *testing.T) {
	html := renderWith(t, map[string][]byte{"templates/index.json": []byte(`{"sections":{"custom":{"type":"custom-section","blocks":{
		"g":{"type":"group","settings":{"direction":"row"},"blocks":{
			"h":{"type":"heading","settings":{"heading":"Small h1","tag":"h1","size":"h4"}},
			"bg":{"type":"button-group","blocks":{
				"b1":{"type":"button","settings":{"label":"First","link":"/shop/"}},
				"b2":{"type":"button","settings":{"label":"Second","link":"/about/","style":"secondary"}}},"block_order":["b1","b2"]}},
			"block_order":["h","bg"]}},"block_order":["g"]}},"order":["custom"]}`)}, "index", bindings())
	group := strings.Index(html, `data-merqa-block-id="g"`)
	heading := strings.Index(html, `data-merqa-block-id="h"`)
	buttons := strings.Index(html, `data-merqa-block-id="bg"`)
	first, second := strings.Index(html, `>First<`), strings.Index(html, `>Second<`)
	if group < 0 || heading < group || buttons < heading || first < buttons || second < first {
		t.Fatalf("group → heading, button-group → buttons did not render in order (%d %d %d %d %d)", group, heading, buttons, first, second)
	}
	if !regexp.MustCompile(`<h1 class="[^"]*t-h4[^"]*"[^>]*>Small h1</h1>`).MatchString(html) {
		t.Error("heading tag h1 with visual size h4")
	}
	if !strings.Contains(html, `href="/about/"`) {
		t.Error("nested button link lost")
	}

	// Each block's presets and each block in isolation validate and render.
	files, _ := starter.Files()
	var blocks []string
	for path := range files {
		if strings.HasPrefix(path, "blocks/") && strings.HasSuffix(path, ".liquid") {
			blocks = append(blocks, strings.TrimSuffix(strings.TrimPrefix(path, "blocks/"), ".liquid"))
		}
	}
	for _, want := range []string{"group", "heading", "text", "button", "button-group", "image", "icon", "accordion", "spacer", "divider"} {
		found := false
		for _, b := range blocks {
			found = found || b == want
		}
		if !found {
			t.Errorf("missing theme block %s", want)
		}
	}
	for _, b := range blocks {
		tpl := `{"sections":{"s":{"type":"custom-section","blocks":{"x":{"type":"` + b + `"}},"block_order":["x"]}},"order":["s"]}`
		overlay := map[string][]byte{"templates/index.json": []byte(tpl)}
		base, paths := reader(t)
		r := themeproto.OverlayReader{Base: base, Files: overlay}
		issues := validateTheme(t, r, paths)
		if strings.HasPrefix(b, "_") {
			if len(issues) == 0 {
				t.Errorf("private block %s unexpectedly allowed under @theme", b)
			}
			continue
		}
		for _, issue := range issues {
			t.Errorf("block %s: %s%s: %s", b, issue.Path, issue.Pointer, issue.Message)
		}
		renderWith(t, overlay, "index", bindings())
	}
}

func sectionSchema(t *testing.T, path string) (out struct {
	Settings []struct {
		Type, ID string
		Min, Max *float64
		Default  interface{}
	} `json:"settings"`
	Blocks []struct{ Type string } `json:"blocks"`
}) {
	t.Helper()
	files, _ := starter.Files()
	body := string(files[path])
	_, rest, ok := strings.Cut(body, "{% schema %}")
	raw, _, ok2 := strings.Cut(rest, "{% endschema %}")
	if !ok || !ok2 {
		t.Fatalf("%s has no schema", path)
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("%s schema: %v", path, err)
	}
	return out
}

// The header keeps the setting ids generation and checkout branding read;
// mega menus attach to the menu item they name; transparency is opted into
// by the first section.
func TestStarterHeaderContracts(t *testing.T) {
	types := map[string]string{}
	for _, s := range sectionSchema(t, "sections/header.liquid").Settings {
		types[s.ID] = s.Type
	}
	if types["menu"] != "link_list" {
		t.Fatalf("header setting menu changed: %v", types)
	}
	// checkout-layout.md: the logo is the theme's logo setting (Logo and
	// favicon), as in Horizon; no header-group section may hold its own
	// logo, or checkout branding would take that one (older themes).
	for _, id := range []string{"logo", "logo_inverse", "logo_width"} {
		if _, ok := types[id]; ok {
			t.Errorf("header keeps the section setting %q; the logo is a theme setting", id)
		}
	}
	files, _ := starter.Files()
	var group struct {
		Sections map[string]struct{ Type string } `json:"sections"`
		Order    []string                         `json:"order"`
	}
	if err := json.Unmarshal(files["sections/header-group.json"], &group); err != nil {
		t.Fatal(err)
	}
	headers := 0
	for _, id := range group.Order {
		typ := group.Sections[id].Type
		if typ == "header" {
			headers++
		}
		for _, s := range sectionSchema(t, "sections/"+typ+".liquid").Settings {
			if s.ID == "logo" {
				t.Errorf("header-group section %s also has a logo setting", typ)
			}
		}
	}
	if headers != 1 {
		t.Fatalf("header-group has %d header sections", headers)
	}

	b := bindings()
	b[refs.ResourcesBinding] = map[string]interface{}{
		"menu:main": map[string]interface{}{"id": "main", "title": "Main", "links": []interface{}{
			map[string]interface{}{"title": "Shop", "url": "/shop/", "active": false, "links": []interface{}{
				map[string]interface{}{"title": "Lamps", "url": "/collections/lamps/", "links": []interface{}{map[string]interface{}{"title": "Desk lamps", "url": "/collections/desk-lamps/", "links": []interface{}{}}}},
				map[string]interface{}{"title": "Chairs", "url": "/collections/chairs/", "links": []interface{}{}},
			}},
			map[string]interface{}{"title": "Journal", "url": "/journal/", "active": true, "links": []interface{}{
				map[string]interface{}{"title": "Stories", "url": "/journal/stories/", "links": []interface{}{}},
			}},
		}},
		"image:7": image("promo"),
	}
	html := renderWith(t, map[string][]byte{
		"sections/header-group.json": []byte(`{"type":"header","name":"Header","sections":{"header":{"type":"header","settings":{"menu":{"kind":"menu","id":"main"},"transparent":true},
			"blocks":{"m":{"type":"mega-menu","settings":{"menu_item":"shop","image_1":{"kind":"image","id":"7"},"heading_1":"New lamps"}}},"block_order":["m"]}},"order":["header"]}`),
		"templates/index.json": []byte(`{"sections":{"hero":{"type":"hero","settings":{"allow_transparent_header":true}},"text":{"type":"rich-text"}},"order":["hero","text"]}`),
	}, "index", b)
	shop := between(html, `>Shop<`, `>Journal<`)
	journal := html[strings.Index(html, `>Journal<`):]
	if !strings.Contains(shop, "New lamps") || !strings.Contains(shop, "promo-768x576.jpg") || !strings.Contains(shop, `href="/collections/desk-lamps/"`) {
		t.Error("the mega menu for Shop lacks its promotion or third level")
	}
	if strings.Contains(journal, "New lamps") {
		t.Error("the Shop promotion leaked into another menu item")
	}
	if !strings.Contains(html, `aria-current="page"`) || !strings.Contains(html, `aria-expanded="false"`) {
		t.Error("menu state attributes missing")
	}
	if !strings.Contains(html, "data-transparent") || strings.Count(html, "data-allow-transparent-header") != 1 {
		t.Error("transparent header markers: header opts in, only the hero allows it")
	}
	css := string(files["assets/theme.css"])
	if !strings.Contains(css, ":first-child [data-allow-transparent-header]") {
		t.Error("theme.css does not gate transparency on the first section")
	}
}

// The header logo's size is set on the Header section, where a merchant
// looks for it, not in Theme settings; the logo image stays a theme setting.
func TestStarterHeaderLogoHeight(t *testing.T) {
	want := map[string]float64{"logo_height": 36, "logo_height_mobile": 28}
	for _, s := range sectionSchema(t, "sections/header.liquid").Settings {
		d, ok := want[s.ID]
		if !ok {
			continue
		}
		delete(want, s.ID)
		if s.Type != "range" || s.Min == nil || *s.Min != 12 || s.Max == nil || *s.Max != 100 || s.Default != d {
			t.Errorf("header %s: %s %v–%v default %v, want range 12–100 default %v", s.ID, s.Type, s.Min, s.Max, s.Default, d)
		}
	}
	if len(want) > 0 {
		t.Errorf("header lacks %v", want)
	}
	files, _ := starter.Files()
	var groups []struct {
		Settings []struct{ ID string } `json:"settings"`
	}
	if err := json.Unmarshal(files["config/settings_schema.json"], &groups); err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		for _, s := range g.Settings {
			if s.ID == "logo_height" || s.ID == "logo_height_mobile" {
				t.Errorf("theme settings still have %s; it belongs to the header", s.ID)
			}
		}
	}

	header := func(settings string) map[string][]byte {
		return map[string][]byte{"sections/header-group.json": []byte(`{"type":"header","name":"Header","sections":{"header":{"type":"header","settings":` + settings + `}},"order":["header"]}`)}
	}
	html := renderWith(t, header(`{"logo_height":50,"logo_height_mobile":30}`), "index", bindings())
	if !strings.Contains(html, "--merqa-logo-height: 50px; --merqa-logo-height-mobile: 30px") {
		t.Errorf("header does not size the logo from its settings: %s", between(html, `<header`, `>`))
	}
	html = renderWith(t, header(`{}`), "index", bindings())
	if !strings.Contains(html, "--merqa-logo-height: 36px; --merqa-logo-height-mobile: 28px") {
		t.Errorf("header logo defaults: %s", between(html, `<header`, `>`))
	}
}

func renderRaw(t *testing.T, template string) string {
	t.Helper()
	r, _ := reader(t)
	out, err := client.RenderPage(workerContext(t), r, template, bindings())
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// The 2.0 section inventory (plan "区块清单"): every section exists; sections
// a merchant adds carry presets that save and render; group-only sections
// declare where they may go.
func TestStarterSectionInventory(t *testing.T) {
	groupOnly := []string{"announcement-bar", "header", "icons-with-text", "footer", "privacy-banner", "newsletter-popup"}
	addable := []string{"hero", "slideshow", "featured-collection", "featured-product", "collection-list", "featured-blog",
		"image-with-text", "media-grid", "multicolumn", "rich-text", "newsletter", "testimonials", "logo-list", "faq", "video", "contact-form",
		"custom-section", "product-recommendations", "recently-viewed", "collection-banner",
		// Common marketing sections merchants expect from premium themes.
		"image-compare", "multiple-images-with-text", "timeline", "comparison-table", "press", "image-reveal",
		"product-hotspots", "content-tabs", "big-text", "scrolling-images", "specifications"}
	main := []string{"main-product", "main-collection", "main-search", "main-cart", "main-page", "main-blog", "main-article", "main-404",
		"main-wishlist"}
	files, _ := starter.Files()
	type preset struct {
		Name       string                     `json:"name"`
		Settings   map[string]json.RawMessage `json:"settings"`
		Blocks     json.RawMessage            `json:"blocks"`
		BlockOrder []string                   `json:"block_order"`
	}
	schemaOf := func(name string) (s struct {
		EnabledOn  map[string]json.RawMessage `json:"enabled_on"`
		DisabledOn map[string]json.RawMessage `json:"disabled_on"`
		Presets    []preset                   `json:"presets"`
	}) {
		body, ok := files["sections/"+name+".liquid"]
		if !ok {
			t.Errorf("missing section %s", name)
			return
		}
		_, rest, _ := strings.Cut(string(body), "{% schema %}")
		raw, _, _ := strings.Cut(rest, "{% endschema %}")
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			t.Errorf("%s schema: %v", name, err)
		}
		return
	}
	for _, name := range groupOnly {
		if s := schemaOf(name); s.EnabledOn == nil && s.DisabledOn == nil {
			t.Errorf("group section %s is not limited with enabled_on/disabled_on", name)
		}
	}
	for _, name := range main {
		schemaOf(name)
	}
	base, paths := reader(t)
	for _, name := range addable {
		s := schemaOf(name)
		if len(s.Presets) == 0 {
			t.Errorf("section %s has no preset", name)
			continue
		}
		for _, p := range s.Presets {
			doc := map[string]interface{}{"type": name}
			if p.Settings != nil {
				doc["settings"] = p.Settings
			}
			if len(p.Blocks) > 0 && string(p.Blocks) != "null" {
				doc["blocks"] = p.Blocks
				doc["block_order"] = p.BlockOrder
			}
			tpl, _ := json.Marshal(map[string]interface{}{"sections": map[string]interface{}{"s": doc}, "order": []string{"s"}})
			overlay := map[string][]byte{"templates/index.json": tpl}
			r := themeproto.OverlayReader{Base: base, Files: overlay}
			for _, issue := range validateTheme(t, r, paths) {
				t.Errorf("%s preset %q: %s%s: %s", name, p.Name, issue.Path, issue.Pointer, issue.Message)
			}
			renderWith(t, overlay, "index", bindings())
		}
	}
}

// Native product capabilities render when the product has them and stay
// silent when it does not: customization fields, quantity prices, reviews and
// the wishlist (plan D9).
func TestStarterProductCapabilities(t *testing.T) {
	plain := renderWith(t, nil, "product", bindings())
	if strings.Contains(plain, "data-recently-viewed") {
		t.Fatal("recently viewed should be opt-in on product pages")
	}
	for _, absent := range []string{"<table"} {
		if strings.Contains(between(plain, `data-product>`, `data-product-json`), absent) {
			t.Errorf("a product without capabilities renders %q", absent)
		}
	}
	b := bindings()
	p := b["product"].(map[string]interface{})
	p["customization_fields"] = []interface{}{map[string]interface{}{"key": "engraving", "label": "Engraving", "type": "text", "required": true, "max_length": 20}}
	variant := p["selected_or_first_available_variant"].(map[string]interface{})
	variant["quantity_prices"] = []interface{}{map[string]interface{}{"minimum_quantity": 5, "price": 2200}}
	p["variants"] = []interface{}{variant}
	html := renderWith(t, nil, "product", b)
	for _, want := range []string{
		`data-customization-fields="[{&#34;key&#34;:&#34;engraving&#34;`,
		`data-quantity-prices`, `5+`, `$22.00`,
		`data-wishlist-toggle data-product-id="10"`,
		`data-add-to-cart data-btn-price="" data-variant-id="10"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("product page lacks %s", want)
		}
	}
}

// The cart button says what this press adds. Quantity prices and paid
// customizations change that amount, so it stays blank with them, and a
// merchant can turn it off.
func TestStarterCartButtonShowsThePrice(t *testing.T) {
	page := func(settings string) string {
		return renderWith(t, map[string][]byte{"templates/product.json": []byte(`{"sections":{"main":{"type":"main-product","blocks":{"buy":{"type":"_product-buy-buttons","settings":` + settings + `}},"block_order":["buy"]}},"order":["main"]}`)}, "product", bindings())
	}
	if !strings.Contains(page(`{}`), `data-btn-price="$27.00"`) {
		t.Error("the cart button does not carry the price by default")
	}
	if strings.Contains(page(`{"show_price":false}`), `data-btn-price`) {
		t.Error("show_price=false keeps the price on the cart button")
	}
}

// Details fold into rows that hold the product's own blocks; a row whose
// blocks have nothing to show for this product is left out.
func TestStarterAccordionHoldsProductBlocks(t *testing.T) {
	page := func(description string) string {
		b := bindings()
		b["product"].(map[string]interface{})["description"] = description
		return renderWith(t, map[string][]byte{"templates/product.json": []byte(`{"sections":{"main":{"type":"main-product","blocks":{"details":{"type":"accordion","settings":{"heading":"Details","content":""},"blocks":{"description":{"type":"_product-description"}},"block_order":["description"]}},"block_order":["details"]}},"order":["main"]}`)}, "product", b)
	}
	if row := between(page("<p>Solid oak</p>"), `<details class="merqa-block accordion"`, `</details>`); !strings.Contains(row, "<p>Solid oak</p>") {
		t.Errorf("the row lacks the description: %q", row)
	}
	if strings.Contains(page(""), `<details class="merqa-block accordion"`) {
		t.Error("a row with nothing to show is still drawn")
	}
}

// Quick view draws the color dots of the product page (shopping.js reads
// "tones"), so a color option never turns into plain words there.
func TestStarterQuickViewKnowsTheColors(t *testing.T) {
	b := bindings()
	p := b["product"].(map[string]interface{})
	p["options_with_values"] = []interface{}{
		map[string]interface{}{"name": "Farbe", "source_name": "Color", "values": []interface{}{
			map[string]interface{}{"name": "Salbei", "source_name": "Sage"}, map[string]interface{}{"name": "Muster", "source_name": "Pattern"}}},
		map[string]interface{}{"name": "Größe", "source_name": "Size", "values": []interface{}{map[string]interface{}{"name": "L", "source_name": "L"}}},
	}
	html := renderWith(t, nil, "product", b)
	_, raw, _ := strings.Cut(html, `<script type="application/json" data-quick-product-json>`)
	raw, _, _ = strings.Cut(raw, `</script>`)
	var data struct{ Tones []map[string]string }
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		t.Fatalf("quick view data is not JSON: %v", err)
	}
	if len(data.Tones) != 2 || !strings.HasPrefix(data.Tones[0]["Salbei"], "#") || data.Tones[0]["Muster"] != "" || len(data.Tones[1]) != 0 {
		t.Errorf("tones = %v", data.Tones)
	}
}

// Contact, newsletter and comment forms post same-origin JSON to the native
// forms API (storefront-forms.md) with consent and state labels; forms.js
// refuses to submit in preview (covered by forms.test.mjs).
func TestStarterNativeForms(t *testing.T) {
	home := renderWith(t, map[string][]byte{"templates/index.json": []byte(`{"sections":{
		"contact":{"type":"contact-form","blocks":{"order":{"type":"_form-field","settings":{"label":"Order number"}}},"block_order":["order"]},
		"news":{"type":"newsletter"}},"order":["contact","news"]}`)}, "index", bindings())
	article := renderWith(t, nil, "article", bindings())
	for _, tc := range []struct {
		html, kind string
		want       []string
	}{
		{home, "contact", []string{`name="name"`, `name="email"`, `name="text"`, `data-field-label="Order number"`}},
		{home, "subscribe", []string{`name="subscribe_email"`, `type="checkbox" name="consent" value="true" required`}},
		{article, "comment", []string{`data-article-id="41"`, `name="name"`, `name="text"`, `data-comments="41"`}},
	} {
		form := between(tc.html, `action="/api/storefront/v1/forms/`+tc.kind+`" method="post" data-native-form="`+tc.kind+`"`, "</form>")
		if form == "" {
			t.Errorf("%s form does not post same-origin to forms/%s", tc.kind, tc.kind)
			continue
		}
		for _, want := range append(tc.want, "data-label-sending", "data-label-success", "data-label-error", "data-label-unknown", "data-label-preview", "data-form-status") {
			if !strings.Contains(form, want) && !strings.Contains(tc.html, want) {
				t.Errorf("%s form lacks %s", tc.kind, want)
			}
		}
	}
	if strings.Contains(home, `action="http`) || strings.Contains(article, `action="http`) {
		t.Error("a native form posts to another origin")
	}
}

// A menu item whose link is "#" (or empty) is a placeholder grouping: the
// header, its drawers and the search quick links show it as text and never
// as a link to the top of the page (walkthrough 2026-11-05).
func TestStarterMenuPlaceholdersAreNotLinks(t *testing.T) {
	leaf := func(title, url string) map[string]interface{} {
		return map[string]interface{}{"title": title, "url": url, "links": []interface{}{}}
	}
	b := bindings()
	b[refs.ResourcesBinding] = map[string]interface{}{
		"menu:main": map[string]interface{}{"id": "main", "title": "Main", "links": []interface{}{
			map[string]interface{}{"title": "Shop", "url": "#", "links": []interface{}{
				map[string]interface{}{"title": "Audio", "url": "#", "links": []interface{}{leaf("Headphones", "/c/headphones/")}},
				leaf("New", "#"),
				leaf("Chairs", "/c/chairs/"),
			}},
			leaf("Collaborations", ""),
			leaf("Blog", "/blog/"),
		}},
	}
	b["routes"] = map[string]interface{}{"root_url": "/", "search_url": "/search/", "cart_url": "/cart/", "account_url": "/my-account/", "account_wishlist_url": "/my-account/wishlist/", "all_products_url": "/shop/", "checkout_url": "/checkout/", "account_login_url": "/my-account/"}
	for _, layout := range []string{"horizontal", "drawer"} {
		html := renderWith(t, map[string][]byte{
			"sections/header-group.json": []byte(`{"type":"header","name":"Header","sections":{"header":{"type":"header","settings":{"menu":{"kind":"menu","id":"main"}},
				"blocks":{"m":{"type":"mega-menu","settings":{"menu_item":"shop","layout":"` + layout + `"}}},"block_order":["m"]}},"order":["header"]}`),
			"sections/footer-group.json": []byte(`{"type":"footer","name":"Footer","sections":{},"order":[]}`),
			"templates/index.json":       []byte(`{"sections":{},"order":[]}`),
		}, "index", b)
		header := html
		for _, bad := range []string{`href="#"`, `href="/#"`, `href=""`} {
			if strings.Contains(header, bad) {
				i := strings.Index(header, bad)
				t.Errorf("%s mega menu: placeholder rendered as a link (%s): %s", layout, bad, header[max(0, i-300):i+10])
			}
		}
		for _, want := range []string{">New<", ">Collaborations<", `href="/c/headphones/"`, `href="/c/chairs/"`, `href="/blog/"`} {
			if !strings.Contains(header, want) {
				t.Errorf("%s mega menu: %s missing", layout, want)
			}
		}
	}
}

// breadcrumbs reads every breadcrumb nav of a page as text: a link is
// [title](url), the current page *title*, a plain crumb its title.
func breadcrumbs(t *testing.T, html string) []string {
	t.Helper()
	var out []string
	for _, m := range regexp.MustCompile(`(?s)<nav class="breadcrumb( [^"]*)?" aria-label="Breadcrumb">(.*?)</nav>`).FindAllStringSubmatch(html, -1) {
		trail := m[2]
		// The menu levels sit in a wrapper followed by its ellipsis twin for
		// narrow screens; one never comes without the other.
		folded := regexp.MustCompile(`(?s)<span class="breadcrumb-ancestors">(.*?)</span>\s*<span class="breadcrumb-gap" aria-hidden="true"><span>…</span><span>/</span></span>`)
		if n := len(folded.FindAllString(trail, -1)); n > 1 || strings.Count(trail, "breadcrumb-ancestors") != n || strings.Count(trail, "breadcrumb-gap") != n {
			t.Fatalf("breadcrumb menu levels without their narrow-screen ellipsis: %s", m[0])
		}
		trail = folded.ReplaceAllString(trail, "$1")
		trail = strings.ReplaceAll(trail, ` class="breadcrumb-link"`, "")
		trail = regexp.MustCompile(`<span aria-hidden="true">/</span>`).ReplaceAllString(trail, " / ")
		trail = regexp.MustCompile(`<a href="([^"]*)">([^<]*)</a>`).ReplaceAllString(trail, "[$2]($1)")
		trail = regexp.MustCompile(`<span aria-current="page">([^<]*)</span>`).ReplaceAllString(trail, "*$1*")
		trail = regexp.MustCompile(`<span>([^<]*)</span>`).ReplaceAllString(trail, "$1")
		if strings.ContainsAny(trail, "<>") {
			t.Fatalf("unexpected breadcrumb markup: %s", m[0])
		}
		out = append(out, strings.TrimSpace(m[1])+"|"+strings.Join(strings.Fields(trail), " "))
	}
	return out
}

// Products are grouped by collections only, so a breadcrumb follows the
// store's main menu: the path of menu links above the collection, to three
// levels. A product uses the first of its collections the menu links to,
// else its first collection, else Shop all. A menu item that only groups
// others ("#" or no address) is text, never a link.
func TestStarterBreadcrumbFollowsTheMenu(t *testing.T) {
	leaf := func(title, url string) map[string]interface{} {
		return map[string]interface{}{"title": title, "url": url, "links": []interface{}{}}
	}
	ref := func(id, title, url string) map[string]interface{} {
		return map[string]interface{}{"id": id, "handle": strings.ToLower(title), "title": title, "url": url}
	}
	menu := map[string]interface{}{"id": "1", "title": "Main menu", "links": []interface{}{
		leaf("Home", "/"),
		map[string]interface{}{"title": "Shop", "url": "#", "links": []interface{}{
			map[string]interface{}{"title": "Lighting", "url": "/collections/lighting/", "links": []interface{}{
				leaf("Desk lamps", "/collections/desk-lamps/"),
			}},
			leaf("Chairs & stools", "/collections/chairs/"),
		}},
		map[string]interface{}{"title": "Gifts", "url": "/collections/gifts/", "links": []interface{}{
			leaf("Sale", "/collections/sale/"),
			leaf("Chairs again", "/collections/chairs/"),
		}},
		leaf("Journal", "/journal/"),
	}}
	unlisted := ref("3", "Unlisted <b>", "/collections/unlisted/?a=1&b=2")
	desk := ref("4", "Desk lamps", "/collections/desk-lamps/")
	sale := ref("5", "Sale", "/collections/sale/")
	chairs := ref("6", "Chairs & stools", "/collections/chairs/")
	gifts := ref("7", "Gifts", "/collections/gifts/")

	for _, tc := range []struct {
		name        string
		collections []interface{}
		menu        interface{}
		want        string
	}{
		{"the first collection the menu links to, under its parents", []interface{}{unlisted, desk, sale}, menu,
			"|[Home](/) / Shop / [Lighting](/collections/lighting/) / [Desk lamps](/collections/desk-lamps/) / *Tee*"},
		{"product order decides, not menu order", []interface{}{sale, desk}, menu,
			"|[Home](/) / [Gifts](/collections/gifts/) / [Sale](/collections/sale/) / *Tee*"},
		{"a link found twice takes its first menu path", []interface{}{chairs}, menu,
			"|[Home](/) / Shop / [Chairs &amp; stools](/collections/chairs/) / *Tee*"},
		{"a top-level collection has no parents", []interface{}{gifts}, menu,
			"|[Home](/) / [Gifts](/collections/gifts/) / *Tee*"},
		{"no collection in the menu: the first collection", []interface{}{unlisted, ref("8", "Other", "/collections/other/")}, menu,
			"|[Home](/) / [Unlisted &lt;b&gt;](/collections/unlisted/?a=1&amp;b=2) / *Tee*"},
		{"no menu: the first collection", []interface{}{desk, sale}, nil,
			"|[Home](/) / [Desk lamps](/collections/desk-lamps/) / *Tee*"},
		{"no collections: Shop all", []interface{}{}, menu,
			"|[Home](/) / [Shop all](/shop/) / *Tee*"},
		{"a product without the field: Shop all", nil, menu,
			"|[Home](/) / [Shop all](/shop/) / *Tee*"},
	} {
		b := bindings()
		delete(b, "collection")
		b["linklists"] = map[string]interface{}{}
		if tc.menu != nil {
			b["linklists"] = map[string]interface{}{"main-menu": tc.menu}
		}
		p := product("10", "Tee")
		if tc.collections != nil {
			p["collections"] = tc.collections
		}
		b["product"] = p
		// Above the product, and after it on phones, where the photo opens the page. Only one shows at a time,
		// and search engines read one.
		page := renderWith(t, nil, "product", b)
		want := []string{"hidden md:flex" + tc.want, "breadcrumb-end md:hidden" + tc.want}
		if got := breadcrumbs(t, page); !slices.Equal(got, want) {
			t.Errorf("product, %s:\n got %q\nwant %q", tc.name, got, want)
		}
		if n := strings.Count(page, `"BreadcrumbList"`); n > 1 {
			t.Errorf("product, %s: %d breadcrumb descriptions", tc.name, n)
		}
	}

	collection := func(title, url string) map[string]interface{} {
		return map[string]interface{}{
			"id": "15", "title": title, "handle": "c", "url": url, "description": "", "image": image("c"),
			"products": []interface{}{}, "products_count": 0, "pagination": map[string]interface{}{"pages": 1, "current_page": 1},
		}
	}
	both := map[string][]byte{"templates/collection.json": []byte(`{"sections":{
		"media":{"type":"collection-banner","settings":{"show_image":true}},
		"plain":{"type":"collection-banner","settings":{"show_image":false}},
		"main":{"type":"main-collection","settings":{"show_header":true}}},"order":["media","plain","main"]}`)}
	for _, tc := range []struct {
		name       string
		collection map[string]interface{}
		menu       interface{}
		want       string
	}{
		{"a nested collection, under its parents", collection("Desk lamps", "/collections/desk-lamps/"), menu,
			"[Home](/) / Shop / [Lighting](/collections/lighting/) / *Desk lamps*"},
		{"a child of a group", collection("Chairs & stools", "/collections/chairs/"), menu,
			"[Home](/) / Shop / *Chairs &amp; stools*"},
		{"a top-level collection", collection("Gifts", "/collections/gifts/"), menu, "[Home](/) / *Gifts*"},
		{"a collection the menu does not link to", collection("Unlisted <b>", "/collections/unlisted/"), menu, "[Home](/) / *Unlisted &lt;b&gt;*"},
		{"no menu", collection("Desk lamps", "/collections/desk-lamps/"), nil, "[Home](/) / *Desk lamps*"},
	} {
		b := bindings()
		delete(b, "product")
		b["linklists"] = map[string]interface{}{}
		if tc.menu != nil {
			b["linklists"] = map[string]interface{}{"main-menu": tc.menu}
		}
		b["collection"] = tc.collection
		got := breadcrumbs(t, renderWith(t, both, "collection", b))
		want := []string{"breadcrumb--media|" + tc.want, "|" + tc.want, "|" + tc.want}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("collection, %s:\n got %q\nwant %q", tc.name, got, want)
		}
	}
}

// The product page shows native product.reviews without any app: the rating in the product information
// and, below it, the reviews list. The 1.x client-only snippet (snippets/product-reviews.liquid, which
// fetched every review in the browser) stays removed.
func TestStarterNativeProductReviewsRating(t *testing.T) {
	files, _ := starter.Files()
	if _, ok := files["snippets/product-reviews.liquid"]; ok {
		t.Fatal("legacy starter file snippets/product-reviews.liquid should be removed")
	}
	b := bindings()
	p := b["product"].(map[string]interface{})
	p["reviews"] = map[string]interface{}{
		"average": 4.8,
		"count":   19,
		"allowed": true,
	}
	html := renderWith(t, nil, "product", b)
	if !strings.Contains(html, "data-review-summary") || !strings.Contains(html, ">4.8<") || !strings.Contains(html, "★") {
		t.Fatalf("native product.reviews rating not rendered in Base product page")
	}
	if strings.Contains(html, "data-product-reviews=") {
		t.Fatalf("legacy product-reviews snippet still rendered")
	}
}

// reviewsPage renders the product template with the given rating and reviews block settings and product.reviews.
func reviewsPage(t *testing.T, rating, list string, reviews map[string]interface{}) string {
	t.Helper()
	tpl := `{"sections":{"main":{"type":"main-product","blocks":{"rating":{"type":"_product-rating","settings":` + rating + `}},"block_order":["rating"]},
		"reviews":{"type":"product-reviews","blocks":{"reviews":{"type":"_product-reviews","static":true,"settings":` + list + `}}}},"order":["main","reviews"]}`
	b := bindings()
	if reviews != nil {
		b["product"].(map[string]interface{})["reviews"] = reviews
	}
	return renderWith(t, map[string][]byte{"templates/product.json": []byte(tpl)}, "product", b)
}

// Reviews are a built-in feature: the star rating and the product reviews list are native Starter blocks
// (blocks/_product-rating, blocks/_product-reviews in sections/product-reviews) that render product.reviews
// with no app installed, and nothing in the theme names an app:// block.
func TestReviewBlocksAreNativeStarterBlocks(t *testing.T) {
	files, _ := starter.Files()
	for path, body := range files {
		if strings.Contains(string(body), "app://") {
			t.Errorf("%s references an app:// block", path)
		}
	}
	for _, path := range []string{"blocks/_product-rating.liquid", "blocks/_product-reviews.liquid", "sections/product-reviews.liquid", "snippets/review.liquid", "assets/reviews.js", "assets/reviews.css"} {
		body, ok := files[path]
		if !ok {
			t.Fatalf("missing native review file %s", path)
		}
		for _, app := range []string{"@app", "block.app", "app.metafields", "star_rating.", "product_reviews."} {
			if strings.Contains(string(body), app) {
				t.Errorf("%s still uses the app extension mechanism %q", path, app)
			}
		}
	}
	var product struct {
		Sections map[string]struct {
			Type   string                           `json:"type"`
			Blocks map[string]struct{ Type string } `json:"blocks"`
		} `json:"sections"`
		Order []string `json:"order"`
	}
	if err := json.Unmarshal(files["templates/product.json"], &product); err != nil {
		t.Fatal(err)
	}
	if len(product.Order) < 2 || product.Order[0] != "main" || product.Sections[product.Order[1]].Type != "product-reviews" ||
		product.Sections[product.Order[1]].Blocks["reviews"].Type != "_product-reviews" || product.Sections["main"].Blocks["rating"].Type != "_product-rating" {
		t.Fatalf("the default product template must show the rating and, right below the product, its reviews: %+v", product)
	}

	reviews := func() map[string]interface{} {
		return map[string]interface{}{
			"average": 4.5, "count": 2, "pages": 3, "allowed": true,
			"rating_counts": map[string]interface{}{"5": 1, "4": 1, "3": 0, "2": 0, "1": 0},
			"items": []interface{}{
				map[string]interface{}{"id": 7, "reviewer": "Ada <b>", "rating": 5, "title": "Soft", "text": "Great <script>tee</script>", "verified": true, "created_at": "2025-04-01T10:00:00Z",
					"media":   []interface{}{map[string]interface{}{"url": "/ugc/a.webp", "mime_type": "image/webp", "name": "front"}, map[string]interface{}{"url": "/ugc/b.mp4", "mime_type": "video/mp4"}},
					"replies": []interface{}{map[string]interface{}{"reviewer": "Demo & Co", "text": "Thank you!"}}},
				map[string]interface{}{"id": 8, "reviewer": "Bo", "rating": 4, "text": "Fine", "created_at": "2025-03-01T10:00:00Z"},
			},
		}
	}

	// Rating: five stars with the count, linking to the list the reviews block prints.
	html := reviewsPage(t, `{}`, `{}`, reviews())
	for _, want := range []string{
		`href="#reviews-10"`, `id="reviews-10"`, `data-review-summary`, `--rating: 4.5`, `(2)`,
		`data-merqa-reviews-root`, `data-product-id="10"`, `data-pages="3"`, `>4.5<`, `2 reviews`,
		`data-merqa-rev-filter-rating="5"`, `data-merqa-rev-filter-rating="1"`, `--merqa-rev-pct: 50%`,
		`Ada &lt;b&gt;`, `Great &lt;script&gt;tee&lt;/script&gt;`, `>Soft<`, `Verified purchase`,
		`data-merqa-rev-lightbox="/ugc/a.webp"`, `alt="front"`, `<video class="merqa-rev-thumb" src="/ugc/b.mp4"`,
		`Reply from Demo &amp; Co`, `Thank you!`, `data-merqa-rev-more-wrap`, `data-merqa-rev-open-write`, `data-merqa-rev-write-dialog`,
		`Customer reviews`, `<script src="reviews.js" defer>`, `<link href="reviews.css" rel="stylesheet"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("native review blocks lack %s", want)
		}
	}
	if n := strings.Count(html, `<article class="merqa-rev-item">`); n != 2 {
		t.Errorf("%d review items, want 2", n)
	}
	if n := strings.Count(html, `class="merqa-rev-bar"`); n != 5 {
		t.Errorf("%d breakdown bars, want 5", n)
	}
	for _, zero := range []string{"3", "2", "1"} {
		if !strings.Contains(html, `data-merqa-rev-filter-rating="`+zero+`" aria-pressed="false" aria-label="Show `+zero+`-star reviews (0)" disabled`) {
			t.Errorf("the %s-star bar should be disabled at zero reviews", zero)
		}
	}
	if strings.Contains(html, "<script>tee") || strings.Contains(html, "app://") || strings.Contains(html, "data-merqa-app") {
		t.Error("review text must be escaped and the page must not name an app")
	}

	// Compact rating, a star color, no link; a merchant heading, no breakdown (rating chips instead) and no write button.
	html = reviewsPage(t, `{"compact":true,"link_to_reviews":false,"star_color":"#b45309"}`, `{"heading":"What buyers say","show_histogram":false,"show_write_button":false,"star_color":"#b45309"}`, reviews())
	for _, want := range []string{`class="rating rating-compact"`, `--merqa-star: #b45309`, `--merqa-rev-star-color: #b45309`, `What buyers say`, `class="merqa-rev-chip" data-merqa-rev-filter-rating="5"`} {
		if !strings.Contains(html, want) {
			t.Errorf("configured review blocks lack %s", want)
		}
	}
	for _, not := range []string{`href="#reviews-10"`, `class="merqa-rev-bar"`, `data-merqa-rev-open-write`, `data-merqa-rev-write-dialog`} {
		if strings.Contains(html, not) {
			t.Errorf("configured review blocks still print %s", not)
		}
	}

	// No reviews: the rating hides (or says so when the merchant shows it), and the list is an invitation to write.
	empty := map[string]interface{}{"average": 0, "count": 0, "allowed": true, "items": []interface{}{}}
	html = reviewsPage(t, `{}`, `{}`, empty)
	if strings.Contains(html, "data-review-summary") {
		t.Error("the rating shows for a product without reviews")
	}
	for _, want := range []string{`id="reviews-10"`, `merqa-rev-empty-state`, `No reviews yet. Be the first to share your experience.`, `data-merqa-rev-open-write`} {
		if !strings.Contains(html, want) {
			t.Errorf("empty reviews block lacks %s", want)
		}
	}
	if strings.Contains(html, `class="merqa-rev-item"`) || strings.Contains(html, `merqa-rev-layout`) {
		t.Error("empty reviews block prints a list")
	}
	html = reviewsPage(t, `{"hide_when_empty":false}`, `{}`, empty)
	if !strings.Contains(html, "data-review-empty") || !strings.Contains(html, ">No reviews yet<") {
		t.Error("hide_when_empty off should say there are no reviews yet")
	}
	// Reviews closed for the product: nothing invites a new one.
	closed := reviews()
	closed["allowed"] = false
	if html = reviewsPage(t, `{}`, `{}`, closed); strings.Contains(html, "data-merqa-rev-open-write") {
		t.Error("a product closed for reviews still offers the write button")
	}
	// A product without review data at all (a preview fixture) renders the page.
	reviewsPage(t, `{}`, `{}`, nil)
}

// The wishlist is in the header bar from the tablet width by default, with its
// count in its accessible name; on phones it is in the menu, so the bar stays
// one icon against two, and saving a product links the list at once (theme.js).
// A merchant who turns the icon off keeps it off; the menu still links the list.
// The cart icon is a bag unless the merchant picks a cart.
func TestStarterHeaderIcons(t *testing.T) {
	b := bindings()
	b["routes"] = map[string]interface{}{"root_url": "/", "search_url": "/search/", "cart_url": "/cart/", "checkout_url": "/checkout/", "account_url": "/my-account/", "account_login_url": "/my-account/", "account_wishlist_url": "/my-account/wishlist/", "all_products_url": "/shop/"}
	render := func(settings string) (bar, page string) {
		html := renderWith(t, map[string][]byte{
			"sections/header-group.json": []byte(`{"type":"header","name":"Header","sections":{"header":{"type":"header","settings":` + settings + `}},"order":["header"]}`),
			"sections/footer-group.json": []byte(`{"type":"footer","name":"Footer","sections":{},"order":[]}`),
			"templates/index.json":       []byte(`{"sections":{},"order":[]}`),
		}, "index", b)
		return between(html, `<header`, `</header>`), html
	}
	plain, _ := render(`{}`)
	link := regexp.MustCompile(`(?s)<a class="([^"]*)" href="/my-account/wishlist/" data-wishlist-link([^>]*)>(.*?)</a>`).FindStringSubmatch(plain)
	if link == nil {
		t.Fatal("the header bar has no wishlist link by default")
	}
	if link[1] != "icon-btn hidden md:inline-flex" {
		t.Errorf("the wishlist link's widths: class %q", link[1])
	}
	if strings.Contains(link[2], "aria-label") || !strings.Contains(link[3], `<span class="visually-hidden">Wishlist</span>`) || !strings.Contains(link[3], "data-wishlist-count") {
		t.Errorf("the wishlist link is not named with its count: %s", link[0])
	}
	if !strings.Contains(plain, `data-glyph="bag"`) {
		t.Error("the default cart icon is not the bag")
	}
	off, page := render(`{"show_wishlist":false,"cart_icon":"cart"}`)
	if strings.Contains(off, `data-wishlist-link`) {
		t.Error("show_wishlist=false does not remove the wishlist icon")
	}
	if !strings.Contains(page, `data-wishlist-link`) {
		t.Error("the menu drawer lost its wishlist link")
	}
	if !strings.Contains(off, `data-glyph="cart"`) {
		t.Error("cart_icon=cart does not draw a cart")
	}
}

// The tools stay together at the end wherever the logo sits: one search
// control, shown at every width.
func TestStarterHeaderHasOneSearchControl(t *testing.T) {
	for _, position := range []string{"start", "center"} {
		html := renderWith(t, map[string][]byte{
			"sections/header-group.json": []byte(`{"type":"header","name":"Header","sections":{"header":{"type":"header","settings":{"logo_position":"` + position + `"}}},"order":["header"]}`),
			"templates/index.json":       []byte(`{"sections":{},"order":[]}`),
		}, "index", bindings())
		start, end, ok := strings.Cut(between(html, `<header`, `</header>`), `class="site-header-end"`)
		if !ok {
			t.Fatalf("%s: the header has no end group", position)
		}
		const drawer = `data-dialog-open="search-drawer-`
		if strings.Contains(start, drawer) || strings.Count(end, drawer) != 1 || !regexp.MustCompile(`<a class="icon-btn" [^>]*`+drawer).MatchString(end) {
			t.Errorf("%s: want one search control, in the end group, at every width", position)
		}
	}
}

// The heart ends the product's name row, on the product page and on cards:
// never on the photo, never in the purchase controls. A merchant can turn it
// off for either.
func TestStarterWishlistSitsInTheTitleRow(t *testing.T) {
	const toggle = `data-wishlist-toggle data-product-id="10"`
	page := func(settings string, images bool) string {
		b := bindings()
		p := b["product"].(map[string]interface{})
		p["media"] = p["images"]
		if !images {
			p["images"], p["media"] = []interface{}{}, []interface{}{}
		}
		return renderWith(t, map[string][]byte{"templates/product.json": []byte(`{"sections":{"main":{"type":"main-product","blocks":{"title":{"type":"_product-title","settings":` + settings + `},"buy":{"type":"_product-buy-buttons"}},"block_order":["title","buy"]}},"order":["main"]}`)}, "product", b)
	}
	for _, images := range []bool{true, false} {
		html := page(`{}`, images)
		row := between(html, `class="merqa-block title-row`, `data-add-to-cart`)
		if strings.Count(row, toggle) != 1 || strings.Index(row, "</h1>") > strings.Index(row, toggle) {
			t.Errorf("images %v: the heart does not end the name row", images)
		}
		if strings.Count(html, toggle) != 1 {
			t.Errorf("images %v: the page has more than one heart for the product", images)
		}
	}
	if strings.Contains(page(`{"show_wishlist":false}`, true), toggle) {
		t.Error("show_wishlist=false keeps the heart by the product name")
	}

	card := func(media string) string {
		return renderWith(t, map[string][]byte{"templates/collection.json": []byte(`{"sections":{"main":{"type":"featured-collection","settings":{"collection":{"kind":"collection","id":"1"}},
			"blocks":{"product-card":{"type":"_product-card","static":true,"blocks":{"media":{"type":"_product-card-media","settings":` + media + `},"title":{"type":"_product-card-title"}},"block_order":["media","title"]}}}},"order":["main"]}`)}, "collection", bindings())
	}
	html := card(`{}`)
	if photo := between(html, `pcard-media"`, `title-row`); strings.Contains(photo, "data-wishlist-toggle") || strings.Contains(photo, "data-no-wish") {
		t.Error("the card's heart is on the photo, or marked off by default")
	}
	if !strings.Contains(html, "data-wishlist-toggle") {
		t.Error("a product card has no heart by default")
	}
	// The setting stays on the photo block, where merchants have it; theme.css hides the heart of a marked card.
	if !strings.Contains(card(`{"show_wishlist":false}`), "data-no-wish") {
		t.Error("show_wishlist=false does not mark the card")
	}
}

// Social links are named the way the brands write their names, for screen
// readers (walkthrough 2026-11-05: "x", "instagram").
func TestStarterSocialLinksUseBrandNames(t *testing.T) {
	files, _ := starter.Files()
	var data map[string]interface{}
	if err := json.Unmarshal(files["config/settings_data.json"], &data); err != nil {
		t.Fatal(err)
	}
	current, _ := data["current"].(map[string]interface{})
	if current == nil {
		current = map[string]interface{}{}
		data["current"] = current
	}
	current["social_x"], current["social_tiktok"], current["social_linkedin"] = "https://x.com/a", "https://tiktok.com/@a", "https://linkedin.com/company/a"
	raw, _ := json.Marshal(data)
	html := renderWith(t, map[string][]byte{"config/settings_data.json": raw}, "index", bindings())
	for _, want := range []string{`aria-label="X"`, `aria-label="TikTok"`, `aria-label="LinkedIn"`} {
		if !strings.Contains(html, want) {
			t.Errorf("social link lacks %s", want)
		}
	}
}

// The gallery is product.media in its own order, each image once; the
// selected variant only decides where it starts (Shopify featured_media).
// Review 2026-11-05: the first slide was replaced by the variant's image, so
// that image showed twice and the product's first image was lost.
func TestStarterGalleryKeepsProductMediaAndStartsAtVariant(t *testing.T) {
	media := func(id string, position int) map[string]interface{} {
		return map[string]interface{}{"id": id, "media_type": "image", "position": position, "preview_image": image(id), "src": "https://media.example.com/" + id + ".jpg", "alt": "Alt " + id}
	}
	b := bindings()
	p := b["product"].(map[string]interface{})
	black, brown := image("black"), image("brown")
	p["featured_image"] = black
	p["images"] = []interface{}{black, brown, image("grey")}
	p["media"] = []interface{}{media("black", 1), media("brown", 2), media("grey", 3), media("navy", 4)} // navy only on its variant
	variant := p["selected_or_first_available_variant"].(map[string]interface{})
	variant["image"] = image("navy")
	variant["featured_media"] = media("navy", 4)
	for _, layout := range []string{"grid", "thumbs"} {
		files, _ := starter.Files()
		var tpl map[string]interface{}
		_ = json.Unmarshal(files["templates/product.json"], &tpl)
		main := tpl["sections"].(map[string]interface{})["main"].(map[string]interface{})
		if main["settings"] == nil {
			main["settings"] = map[string]interface{}{}
		}
		main["settings"].(map[string]interface{})["gallery_layout"] = layout
		raw, _ := json.Marshal(tpl)
		html := renderWith(t, map[string][]byte{"templates/product.json": raw}, "product", b)
		gallery := between(html, `data-gallery`, `</merqa-carousel>`)
		for _, id := range []string{"black", "brown", "grey", "navy"} {
			if n := strings.Count(gallery, "media.example.com/"+id+"-768x576.jpg 768w"); n != 1 {
				t.Errorf("%s: gallery shows %s %d times, want once", layout, id, n)
			}
		}
		if strings.Index(gallery, "/black-") > strings.Index(gallery, "/navy-") {
			t.Errorf("%s: the variant image moved ahead of the product's own order", layout)
		}
		if !strings.Contains(gallery, `aria-label="Open image 4 in full screen"`) {
			t.Errorf("%s: gallery buttons lack their numbered names", layout)
		}
		if !strings.Contains(html, `data-start="3"`) {
			t.Errorf("%s: gallery does not start at the selected variant's image (index 3)", layout)
		}
	}
}

// The product page marks every variant-dependent region, so a variant change
// can take them from the server-rendered section (section-rendering.md;
// theme.js MerqaVariantRegions).
func TestStarterVariantRegionsAreMarked(t *testing.T) {
	html := renderWith(t, nil, "product", bindings())
	main := between(html, `data-merqa-section-id="main"`, `data-product-json`)
	for _, region := range []string{"price", "inventory", "quantity-prices"} {
		if !strings.Contains(main, `data-variant-region="`+region+`"`) {
			t.Errorf("the product section does not mark its %s region", region)
		}
	}
}

// The cart drawer is a section of the Overlays group. What it shows still
// comes from Theme settings › Cart (shared with the cart page), so stores
// that configured the cart before keep the same drawer; the section only
// adds its color scheme. Popup and privacy banner ship hidden in the group.
func TestStarterCartDrawerSection(t *testing.T) {
	shopBindings := bindings()
	shopBindings["shop"].(map[string]interface{})["free_shipping_threshold"] = 50
	html := renderWith(t, nil, "index", shopBindings)
	drawer := between(html, `data-merqa-section-id="cart-drawer"`, `</dialog>`)
	if !strings.Contains(drawer, `data-merqa-section-group="overlay-group"`) {
		t.Fatal("the layout does not mount the cart drawer in the overlay group")
	}
	if !strings.Contains(drawer, `data-cart-drawer`) || !strings.Contains(drawer, `data-scheme="scheme-1"`) {
		t.Fatalf("the cart drawer section does not render the drawer with its scheme:\n%s", drawer)
	}
	if !strings.Contains(drawer, `data-threshold="50"`) {
		t.Fatal("the drawer ignores the market free-shipping threshold")
	}
	for _, hidden := range []string{"newsletter-popup", "privacy-banner"} {
		if strings.Contains(html, `data-merqa-section-id="`+hidden+`"`) {
			t.Errorf("%s ships visible; it should start hidden in the Overlays group", hidden)
		}
	}
	if strings.Count(html, `data-cart-drawer`) != 1 {
		t.Fatalf("the page has %d cart drawers, want 1", strings.Count(html, `data-cart-drawer`))
	}

	page := renderWith(t, map[string][]byte{"config/settings_data.json": []byte(`{"current":{"cart_type":"page"}}`)}, "index", bindings())
	if strings.Contains(page, `data-cart-drawer`) {
		t.Error("cart type Page still renders the drawer")
	}
	b := bindings()
	b["template"] = map[string]interface{}{"name": "cart"}
	if cart := renderWith(t, nil, "cart", b); strings.Contains(cart, `data-cart-drawer`) {
		t.Error("the cart page renders the drawer over itself")
	}
}

// Settings › Brand (commerce-settings.md "Brand"): blank theme settings follow the store brand;
// theme settings override it.
func TestStarterFollowsStoreBrand(t *testing.T) {
	b := bindings()
	shop := b["shop"].(map[string]interface{})
	shop["brand"] = map[string]interface{}{
		"logo": image("brand-logo"), "square_logo": image("brand-icon"), "cover_image": nil,
		"slogan": "", "short_description": "",
		"colors":       map[string]interface{}{"primary": "#f0e68c", "accent": ""},
		"social_links": map[string]interface{}{"instagram": "https://instagram.com/brand"},
	}
	html := renderWith(t, map[string][]byte{"config/settings_data.json": []byte(`{"current":{}}`)}, "index", b)
	if logo := between(html, `class="site-logo"`, "</a>"); !strings.Contains(logo, "brand-logo") {
		t.Errorf("header lacks the brand logo: %s", logo)
	}
	for _, want := range []string{`rel="icon" href="https://media.example.com/brand-icon`, "--merqa-accent:#f0e68c;--merqa-on-accent:#111111;", `href="https://instagram.com/brand"`} {
		if !strings.Contains(html, want) {
			t.Errorf("brand default lacks %s", want)
		}
	}
	// The header logo is the theme setting (Logo and favicon), like Horizon's; the primary button colors are the brand color.
	theme := renderWith(t, map[string][]byte{
		"config/settings_data.json": []byte(`{"current":{"logo":{"kind":"image","id":"7"},"palette_primary_button_background":"#c8102e","palette_primary_button_text":"#ffffff","social_instagram":"https://instagram.com/theme"}}`),
	}, "index", b)
	for _, want := range []string{"--merqa-accent:#c8102e;--merqa-on-accent:#ffffff;", `href="https://instagram.com/theme"`} {
		if !strings.Contains(theme, want) {
			t.Errorf("theme override lacks %s", want)
		}
	}
	if logo := between(theme, `class="site-logo"`, "</a>"); !strings.Contains(logo, "media.example.com/hero") {
		t.Errorf("header logo setting not used: %s", logo)
	}
	if strings.Contains(theme, "brand-logo") || strings.Contains(theme, "instagram.com/brand") {
		t.Error("brand replaced a theme setting")
	}
	plain := renderWith(t, map[string][]byte{"config/settings_data.json": []byte(`{"current":{}}`)}, "index", bindings())
	if !strings.Contains(plain, "--merqa-accent:#111111;--merqa-on-accent:#ffffff;") || strings.Contains(plain, `rel="icon"`) {
		t.Error("without a brand the starter keeps its own default")
	}
}

// The stock line shows the count only where the store's Woo stock display
// allows it (variant.inventory_quantity; storefront-shopping.md "Public stock").
func TestStarterStockLineShowsPublicCount(t *testing.T) {
	probe := map[string][]byte{
		"templates/index.json":        []byte(`{"sections":{"a":{"type":"stock-probe"}},"order":["a"]}`),
		"sections/stock-probe.liquid": []byte(`<div>{% for v in shop_probe %}{% render 'product-inventory', variant: v, attributes: '' %}{% endfor %}</div>{% schema %}{"name":"Probe"}{% endschema %}`),
	}
	b := bindings()
	b["shop_probe"] = []interface{}{
		map[string]interface{}{"available": true, "inventory_quantity": 3},
		map[string]interface{}{"available": true, "inventory_quantity": nil},
		map[string]interface{}{"available": false, "inventory_quantity": 4},
	}
	html := renderWith(t, probe, "index", b)
	texts := []string{}
	for _, part := range strings.Split(html, "data-inventory-text>")[1:] {
		text, _, _ := strings.Cut(part, "</span>")
		texts = append(texts, text)
	}
	if len(texts) != 3 || texts[0] != "3 in stock" || texts[1] != "In stock, ready to ship" || texts[2] != "Sold out" {
		t.Fatalf("stock lines = %q", texts)
	}
	if !strings.Contains(html, `data-label-count="[count] in stock"`) {
		t.Fatal("stock line lacks the count label variant switching uses")
	}
}

// The cached theme page carries a form reference only. Definitions and inputs come from the platform.
func TestFormBlockRendersSelectedForm(t *testing.T) {
	render := func(sectionID, blockID string) string {
		template := `{"sections":{
			"form":{"type":"form","settings":{"form":` + sectionID + `}},
			"custom":{"type":"custom-section","blocks":{"contact":{"type":"form","settings":{"form":` + blockID + `}}},"block_order":["contact"]}
		},"order":["form","custom"]}`
		return renderWith(t, map[string][]byte{"templates/index.json": []byte(template)}, "index", bindings())
	}
	html := render("7", "12")
	for _, want := range []string{`data-merqa-built-in-form`, `data-id="7"`, `data-id="12"`, `src="/__merqa/form.js"`, `data-choose=`, `disabled`} {
		if !strings.Contains(html, want) {
			t.Errorf("form missing %s", want)
		}
	}
	// Invalid saved values cannot become a resource URL, even when rendering
	// a theme that was saved before schema validation ran.
	for _, value := range []string{`"7"`, `-1`, `1.5`, `null`} {
		page := render(value, value)
		if strings.Contains(page, "data-merqa-built-in-form") {
			t.Errorf("rendered a form for invalid reference %s", value)
		}
	}
}

// Base adopts Shopify Horizon's composable block architecture: no legacy
// dual-track content settings on core sections and a single H1 on the homepage.
func TestBaseHorizonBlockArchitecture(t *testing.T) {
	if starter.Name != "Base" || !strings.HasPrefix(starter.Version, "2.") {
		t.Fatalf("starter = %s %s, want Base 2.x", starter.Name, starter.Version)
	}
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	sectionCount := 0
	for path := range files {
		if strings.HasPrefix(path, "sections/") && strings.HasSuffix(path, ".liquid") {
			sectionCount++
		}
	}
	if sectionCount < 45 {
		t.Fatalf("section count = %d, want >= 45", sectionCount)
	}

	forbidden := map[string]bool{"heading": true, "subheading": true, "eyebrow": true, "button_label": true}
	for _, name := range []string{
		"hero", "slideshow", "image-with-text", "rich-text", "newsletter", "footer",
		"announcement-bar", "featured-collection", "featured-product", "collection-list",
		"multicolumn", "main-product", "main-collection", "main-search",
	} {
		sc := sectionSchema(t, "sections/"+name+".liquid")
		for _, s := range sc.Settings {
			if forbidden[s.ID] {
				t.Errorf("sections/%s.liquid still exposes legacy content setting %q", name, s.ID)
			}
		}
	}

	heroSchema := sectionSchema(t, "sections/hero.liquid")
	if len(heroSchema.Blocks) != 2 || heroSchema.Blocks[0].Type != "@theme" || heroSchema.Blocks[1].Type != "@app" {
		t.Fatalf("hero blocks = %+v, want one banner of @theme and @app blocks", heroSchema.Blocks)
	}

	home := renderWith(t, nil, "index", bindings())
	if h1s := strings.Count(home, "<h1"); h1s != 1 {
		t.Errorf("homepage has %d <h1> elements, want exactly 1", h1s)
	}
	for _, want := range []string{
		`data-merqa-block-type="_slide"`,
		`data-merqa-block-type="_product-card"`,
		`data-merqa-block-type="_section-header"`,
	} {
		if !strings.Contains(home, want) {
			t.Errorf("homepage lacks %s", want)
		}
	}

	prod := renderWith(t, nil, "product", bindings())
	for _, want := range []string{
		`data-merqa-block-type="_product-title"`,
		`data-merqa-block-type="_product-price"`,
		`data-merqa-block-type="_product-buy-buttons"`,
	} {
		if !strings.Contains(prod, want) {
			t.Errorf("product page lacks %s", want)
		}
	}
}

// The product page prints exactly one schema.org Product node, with the reviews a reviews app shows.
func TestProductPagePrintsOneProductNode(t *testing.T) {
	r, _ := reader(t)
	b := bindings()
	b["product"].(map[string]interface{})["reviews"] = map[string]interface{}{"count": 2, "average": 4.5, "items": []interface{}{map[string]interface{}{"reviewer": "Ada", "rating": 5, "text": "Soft", "created_at": "2025-04-01 10:00:00"}}}
	out, err := client.RenderPage(workerContext(t), r, "product", b)
	if err != nil {
		t.Fatal(err)
	}
	html := string(out)
	if n := strings.Count(html, `"@type":"Product"`); n != 1 {
		t.Fatalf("%d Product nodes", n)
	}
	_, rest, _ := strings.Cut(html, `<script type="application/ld+json">`)
	raw, _, _ := strings.Cut(rest, "</script>")
	var node map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &node); err != nil || node["name"] != "Tee" || node["aggregateRating"] == nil || len(node["review"].([]interface{})) != 1 {
		t.Fatalf("product node %v: %s", err, raw)
	}
}

// Section settings follow Horizon's structure (docs/theme-development): content
// settings, then a "Section layout" group holding color_scheme, then a "Padding"
// group of padding-block-start/end ranges (0–100 px); one name per idea across
// sections; every container that takes theme blocks also takes app blocks; and
// an "apps" section of app blocks only for the editor's Add section › Apps.
func TestStarterSectionLayoutConventions(t *testing.T) {
	files, _ := starter.Files()
	noPadding := map[string]bool{"header": true, "cart-drawer": true, "newsletter-popup": true, "privacy-banner": true}
	legacy := map[string]bool{"padding_top": true, "padding_bottom": true, "width": true, "spacing": true, "layout": true, "style": true,
		"align": true, "alignment": true, "text_alignment": true, "products_to_show": true, "image_position": true, "content_position": true}
	type setting struct {
		Type, ID, Content string
		Min, Max          *float64
		Unit              string
	}
	type schema struct {
		Settings []setting               `json:"settings"`
		Blocks   []struct{ Type string } `json:"blocks"`
		Presets  []json.RawMessage       `json:"presets"`
	}
	parse := func(path string) (s schema, ok bool) {
		_, rest, found := strings.Cut(string(files[path]), "{% schema %}")
		raw, _, _ := strings.Cut(rest, "{% endschema %}")
		if !found {
			return s, false
		}
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return s, true
	}
	schemaWords := settings.SchemaLocale(files, "en")
	for path := range files {
		isSection := strings.HasPrefix(path, "sections/") && strings.HasSuffix(path, ".liquid")
		isBlock := strings.HasPrefix(path, "blocks/") && strings.HasSuffix(path, ".liquid")
		if !isSection && !isBlock {
			continue
		}
		s, ok := parse(path)
		if !ok {
			continue
		}
		hasTheme, hasApp := false, false
		for _, b := range s.Blocks {
			hasTheme = hasTheme || b.Type == "@theme"
			hasApp = hasApp || b.Type == "@app"
		}
		if hasTheme && !hasApp {
			t.Errorf("%s takes @theme blocks but not @app blocks", path)
		}
		if !isSection {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(path, "sections/"), ".liquid")
		group, layoutAt, schemeAt, paddingAt, start, end := "", -1, -1, -1, -1, -1
		for i, x := range s.Settings {
			if x.Type == "header" {
				group = settings.SchemaText(x.Content, schemaWords)
				if group == "Section layout" {
					layoutAt = i
				}
				if group == "Padding" {
					paddingAt = i
				}
				continue
			}
			if legacy[x.ID] {
				t.Errorf("%s keeps the legacy setting id %q", path, x.ID)
			}
			switch x.ID {
			case "color_scheme", "section_width":
				if x.ID == "color_scheme" {
					schemeAt = i
				}
				if group != "Section layout" && name != "cart-drawer" && name != "newsletter-popup" && name != "privacy-banner" {
					t.Errorf("%s: %s is in group %q, want Section layout", path, x.ID, group)
				}
			case "padding-block-start", "padding-block-end":
				if group != "Padding" || x.Type != "range" || x.Min == nil || *x.Min != 0 || x.Max == nil || *x.Max != 100 || x.Unit != "px" {
					t.Errorf("%s: %s must be a 0–100 px range in the Padding group", path, x.ID)
				}
				if x.ID == "padding-block-start" {
					start = i
				} else {
					end = i
				}
			}
		}
		if noPadding[name] {
			continue
		}
		if start < 0 || end < 0 || paddingAt < 0 {
			t.Errorf("%s has no Padding group with padding-block-start and padding-block-end", path)
		}
		if schemeAt >= 0 && (layoutAt < 0 || schemeAt < layoutAt || (paddingAt >= 0 && schemeAt > paddingAt)) {
			t.Errorf("%s: color_scheme belongs in Section layout, before Padding", path)
		}
		if !strings.Contains(string(files[path]), "section-spacing") {
			t.Errorf("%s does not print its padding (snippets/section-spacing)", path)
		}
	}
	apps, ok := parse("sections/apps.liquid")
	if !ok || len(apps.Blocks) != 1 || apps.Blocks[0].Type != "@app" || len(apps.Presets) == 0 {
		t.Errorf("sections/apps.liquid must take app blocks only and have a preset: %+v", apps)
	}
}

// The search term is shopper input from the URL: every branch of the search
// page (results, nothing found, nothing left after a filter) prints it
// escaped.
func TestSearchPageEscapesQuery(t *testing.T) {
	const query = `<img src=x onerror=1>"'`
	tee := product("10", "Tee")
	color := map[string]interface{}{
		"label": "Color", "type": "list", "param_name": "filter.color",
		"values": []interface{}{map[string]interface{}{"label": "Red", "value": "red", "count": 0, "active": true, "url_to_remove": "/search/?q=x"}},
	}
	for name, search := range map[string]map[string]interface{}{
		"results":  {"results_count": 1, "results": []interface{}{tee}},
		"empty":    {"results_count": 0, "results": []interface{}{}},
		"filtered": {"results_count": 0, "results": []interface{}{}, "filters_available": true, "filters": []interface{}{color}, "has_active_filters": true},
	} {
		search["performed"], search["terms"], search["url"] = true, query, "/search/"
		b := bindings()
		b["search"] = search
		b["routes"] = map[string]interface{}{"root_url": "/", "search_url": "/search/", "cart_url": "/cart/", "all_products_url": "/shop/"}
		html := renderWith(t, nil, "search", b)
		if strings.Contains(html, "<img src=x") || strings.Contains(html, `onerror=1>"`) {
			t.Errorf("%s: the query reached the page unescaped", name)
		}
		if !strings.Contains(html, "&lt;img src=x onerror=1&gt;&#34;&#39;") {
			t.Errorf("%s: the query is missing or escaped twice", name)
		}
	}
}

// view_label is a merchant text setting printed as button text.
func TestComparisonTableEscapesViewLabel(t *testing.T) {
	b := bindings()
	b[refs.ResourcesBinding].(map[string]interface{})["product:10"] = product("10", "Tee")
	html := renderWith(t, map[string][]byte{"templates/index.json": []byte(`{"sections":{"compare":{"type":"comparison-table","settings":{"view_label":"<b>Shop</b> & see"},"blocks":{"c1":{"type":"column","settings":{"product":{"kind":"product","id":"10"}}}},"block_order":["c1"]}},"order":["compare"]}`)}, "index", b)
	if strings.Contains(html, "<b>Shop</b>") {
		t.Fatal("view_label reached the page unescaped")
	}
	if !strings.Contains(html, "&lt;b&gt;Shop&lt;/b&gt; &amp; see") {
		t.Fatal("view_label is missing")
	}
}

// Menu URLs and post authors come from WordPress, and url/select settings
// can be pushed through the CLI or API: none of them may break out of an
// attribute or open a tag.
func TestStarterEscapesMerchantURLsAndAttributes(t *testing.T) {
	const evil = `"><img src=x onerror=1>`
	breakout := func(name, html string) {
		t.Helper()
		for _, bad := range []string{"<img src=x", `"><img`} {
			if i := strings.Index(html, bad); i >= 0 {
				t.Errorf("%s: %q reached the page raw: %s", name, bad, html[max(0, i-200):min(len(html), i+40)])
			}
		}
	}
	leaf := func(title, url string) map[string]interface{} {
		return map[string]interface{}{"title": title, "url": url, "links": []interface{}{}}
	}
	b := bindings()
	b[refs.ResourcesBinding] = map[string]interface{}{
		"menu:main": map[string]interface{}{"id": "main", "title": "Main", "links": []interface{}{
			map[string]interface{}{"title": "Shop", "url": "/shop/" + evil, "links": []interface{}{
				map[string]interface{}{"title": "Audio", "url": "/audio/" + evil, "links": []interface{}{leaf("Headphones", "/headphones/"+evil)}},
				leaf("Chairs", "/chairs/"+evil),
			}},
			leaf("Blog", "/blog/"+evil),
		}},
	}
	b["routes"] = map[string]interface{}{"root_url": "/", "search_url": "/search/", "cart_url": "/cart/", "account_url": "/my-account/", "account_wishlist_url": "/my-account/wishlist/", "all_products_url": "/shop/", "checkout_url": "/checkout/", "account_login_url": "/my-account/"}
	evilJSON, _ := json.Marshal(evil)
	files := func(layout string) map[string][]byte {
		return map[string][]byte{
			"sections/header-group.json": []byte(`{"type":"header","name":"Header","sections":{"header":{"type":"header","settings":{"menu":{"kind":"menu","id":"main"}},
				"blocks":{"m":{"type":"mega-menu","settings":{"menu_item":"shop","layout":"` + layout + `"}}},"block_order":["m"]}},"order":["header"]}`),
			"sections/footer-group.json": []byte(`{"type":"footer","name":"Footer","sections":{"footer":{"type":"footer","blocks":{"links":{"type":"menu","settings":{"menu":{"kind":"menu","id":"main"}}}},"block_order":["links"]}},"order":["footer"]}`),
			"templates/index.json": []byte(`{"sections":{"s":{"type":"custom-section","blocks":{
				"h":{"type":"heading","settings":{"heading":"Hi","tag":` + string(evilJSON) + `,"size":` + string(evilJSON) + `}},
				"b":{"type":"button","settings":{"label":"Go","link":` + string(evilJSON) + `}},
				"j":{"type":"button","settings":{"label":"Run","link":"javascript:alert(1)"}}},"block_order":["h","b","j"]}},"order":["s"]}`),
		}
	}
	for _, layout := range []string{"horizontal", "drawer"} {
		html := renderWith(t, files(layout), "index", b)
		breakout(layout+" menu and settings", html)
		if strings.Contains(html, "javascript:") {
			t.Errorf("%s: a javascript: link setting was printed", layout)
		}
		for _, want := range []string{`href="/blog/&#34;&gt;&lt;img src=x onerror=1&gt;"`, `href="/headphones/&#34;&gt;&lt;img src=x onerror=1&gt;"`} {
			if !strings.Contains(html, want) {
				t.Errorf("%s: missing escaped menu link %s", layout, want)
			}
		}
	}

	post := bindings()
	post["article"].(map[string]interface{})["author"] = evil
	html := renderWith(t, nil, "article", post)
	breakout("article author", html)
	if !strings.Contains(html, "&lt;img src=x onerror=1&gt;") {
		t.Error("article author is missing")
	}
}

// LQ-08: template edge cases render correctly.
func TestStarterTemplateEdgeCases(t *testing.T) {
	probe := map[string][]byte{
		"templates/index.json": []byte(`{"sections":{
			"p":{"type":"edge-probe"},
			"t":{"type":"text-ticker"},
			"a":{"type":"content-tabs","blocks":{"x":{"type":"_tab","settings":{"title":"One"}}},"block_order":["x"]},
			"b":{"type":"content-tabs","blocks":{"x":{"type":"_tab","settings":{"title":"Two"}}},"block_order":["x"]},
			"f":{"type":"footer","blocks":{"e":{"type":"email-signup"}},"block_order":["e"]},
			"g":{"type":"footer","blocks":{"e":{"type":"email-signup"}},"block_order":["e"]}
		},"order":["p","t","a","b","f","g"]}`),
		"sections/edge-probe.liquid": []byte(`<div>[rating:{% render 'rating', product: rated %}][stock:{% render 'product-inventory', variant: nil, attributes: '' %}][tiers:{% render 'quantity-prices', variant: nil, attributes: '' %}]</div>{% schema %}{"name":"Probe"}{% endschema %}`),
	}
	b := bindings()
	b["rated"] = map[string]interface{}{"metafields": map[string]interface{}{"reviews": map[string]interface{}{
		"rating": map[string]interface{}{"value": map[string]interface{}{"rating": 4, "scale_max": 0}},
	}}}
	html := renderWith(t, probe, "index", b)
	if rating := between(html, "[rating:", "]["); !strings.Contains(rating, "--rating: 4") {
		t.Errorf("a rating with scale_max 0 = %q, want it read on a scale of 5", rating)
	}
	if stock := between(between(html, "[stock:", "]["), "data-inventory-text>", "</span>"); stock != "data-inventory-text>Sold out" {
		t.Errorf("a product without variants shows %q", stock)
	}
	if tiers := between(html, "[tiers:", "]</div>"); !strings.Contains(tiers, " hidden") {
		t.Errorf("quantity prices without a variant are not hidden: %q", tiers)
	}
	if !strings.Contains(html, `class="ticker-run" aria-hidden="true" inert`) {
		t.Error("the ticker's repeated copy is focusable")
	}
	for _, prefix := range []string{`id="tab-`, `id="panel-`, `id="newsletter-email-`} {
		ids := map[string]bool{}
		for _, part := range strings.Split(html, prefix)[1:] {
			id, _, _ := strings.Cut(part, `"`)
			if ids[id] {
				t.Errorf("%s%s\" appears twice on one page", prefix, id)
			}
			ids[id] = true
		}
		if len(ids) < 2 {
			t.Errorf("%s: found %d ids, want one per section", prefix, len(ids))
		}
	}
}

// No Pickup in store for now (user 2026-11-25; shipping.md "Pickup in store":
// dormant, no UI): Base has no pickup block, snippet, strings or script, so
// the theme editor offers no "Pickup availability", and a variant that still
// carries pickup data (the dormant drop) renders nothing about pickup.
func TestStarterHasNoPickup(t *testing.T) {
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	for path, body := range files {
		if strings.Contains(strings.ToLower(path), "pickup") {
			t.Errorf("Base still ships %s", path)
		}
		// Delivery to a carrier pickup point (pickup-points.md) is another feature: the platform checkout's, receipt's
		// and account's words for it are the only pickup strings a locale may carry.
		if strings.HasPrefix(path, "locales/") && strings.HasSuffix(path, ".json") && !strings.HasSuffix(path, ".schema.json") {
			body = withoutPickupPointWords(t, path, body)
		}
		if strings.Contains(strings.ToLower(string(body)), "pickup") {
			t.Errorf("%s still mentions pickup", path)
		}
	}
	b := bindings()
	p := b["product"].(map[string]interface{})
	variant := p["selected_or_first_available_variant"].(map[string]interface{})
	variant["pickup_locations"] = []interface{}{map[string]interface{}{"id": 7, "name": "Studio counter", "address": "1 Mill Lane", "available": true, "pick_up_time": "two_hours"}}
	p["variants"] = []interface{}{variant}
	main := between(renderWith(t, nil, "product", b), `data-merqa-section-id="main"`, `data-product-json`)
	if strings.Contains(strings.ToLower(main), "pickup") || strings.Contains(main, "Studio counter") {
		t.Errorf("the product page shows pickup: %s", main)
	}
}

func TestHeroImageFocus(t *testing.T) {
	b := bindings()
	b[refs.ResourcesBinding] = map[string]any{"image:7": image("room"), "image:8": image("portrait")}
	page := renderWith(t, map[string][]byte{
		"templates/index.json": []byte(`{"sections":{
			"hero":{"type":"hero","settings":{"image":{"kind":"image","id":"7"},"image_focus_x":0,"image_focus_y":100}},
			"show":{"type":"slideshow","blocks":{
				"first":{"type":"_slide","settings":{"image":{"kind":"image","id":"7"},"image_focus_x":96,"image_focus_y":40,"image_mobile":{"kind":"image","id":"8"}}},
				"next":{"type":"_slide","settings":{"image":{"kind":"image","id":"7"}}}},"block_order":["first","next"]}
		},"order":["hero","show"]}`),
	}, "index", b)
	for _, want := range []string{"--image-focus: 0% 100%", "--image-focus: 96% 40%", "--image-focus: 50% 50%", `<source media="(max-width: 767px)"`} {
		if !strings.Contains(page, want) {
			t.Errorf("missing image placement %q", want)
		}
	}
}

// LQ-06: a slideshow set to load its first image first preloads only that
// slide's image; later slides load lazily.
func TestOnlyTheFirstSlidePreloads(t *testing.T) {
	b := bindings()
	b[refs.ResourcesBinding] = map[string]interface{}{"image:7": image("one"), "image:8": image("two"), "image:9": image("three")}
	html := renderWith(t, map[string][]byte{
		"templates/index.json": []byte(`{"sections":{"show":{"type":"slideshow","settings":{"preload":true},"blocks":{
			"s1":{"type":"_slide","settings":{"image":{"kind":"image","id":"7"}}},
			"s2":{"type":"_slide","settings":{"image":{"kind":"image","id":"8"}}},
			"s3":{"type":"_slide","settings":{"image":{"kind":"image","id":"9"}}}},"block_order":["s1","s2","s3"]}},"order":["show"]}`),
	}, "index", b)
	imgs := regexp.MustCompile(`<img [^>]*>`).FindAllString(html, -1)
	eager := 0
	for _, img := range imgs {
		if strings.Contains(img, `fetchpriority="high"`) {
			eager++
			if !strings.Contains(img, "one") {
				t.Errorf("a later slide preloads: %s", img)
			}
		}
	}
	if eager != 1 {
		t.Fatalf("%d slide images preload, want the first only", eager)
	}
}

func TestPriorPriceRendering(t *testing.T) {
	r, _ := reader(t)
	for _, page := range []string{"product", "collection"} {
		for _, enabled := range []bool{true, false} {
			b := bindings()
			var p map[string]interface{}
			if page == "product" {
				p = b["product"].(map[string]interface{})
			} else {
				p = b["collection"].(map[string]interface{})["products"].([]interface{})[0].(map[string]interface{})
			}
			if page == "product" {
				p["on_sale"] = true // A sibling can qualify even when this selected variant cannot.
				p["selected_or_first_available_variant"].(map[string]interface{})["compare_at_price"] = nil
			}
			if enabled {
				p["lowest_prior_price"] = 3100
				p["selected_or_first_available_variant"].(map[string]interface{})["lowest_prior_price"] = 3100
			}
			out, err := client.RenderPage(workerContext(t), r, page, b)
			if err != nil {
				t.Fatal(err)
			}
			if page == "product" && !strings.Contains(string(out), "data-variant-sale-badge hidden") {
				t.Fatal("a sibling's sale must not advertise an unqualified selected offer")
			}
			if strings.Contains(string(out), "$31.00") != enabled {
				t.Fatalf("%s prior price, enabled=%v", page, enabled)
			}
		}
	}
}

func TestPriceInformationRendering(t *testing.T) {
	r, _ := reader(t)
	for _, page := range []string{"product", "collection"} {
		for _, enabled := range []bool{true, false} {
			b := bindings()
			p := b["product"].(map[string]interface{})
			if page == "collection" {
				p = b["collection"].(map[string]interface{})["products"].([]interface{})[0].(map[string]interface{})
			}
			if enabled {
				value := map[string]interface{}{"amount": 1234, "reference": "kg"}
				p["unit_price"] = value
				p["selected_or_first_available_variant"].(map[string]interface{})["unit_price"] = value
			}
			out, err := client.RenderPage(workerContext(t), r, page, b)
			if err != nil || strings.Contains(string(out), "$12.34 / kg") != enabled {
				t.Fatalf("%s unit price enabled=%v, err=%v", page, enabled, err)
			}
		}
	}
}

func TestTaxShippingNoticeRendering(t *testing.T) {
	r, _ := reader(t)
	for _, page := range []string{"product", "collection"} {
		for _, enabled := range []bool{true, false} {
			b := bindings()
			p := b["product"].(map[string]interface{})
			if page == "collection" {
				p = b["collection"].(map[string]interface{})["products"].([]interface{})[0].(map[string]interface{})
			}
			if enabled {
				value := map[string]interface{}{"tax": "included", "shipping": "calculated", "shipping_url": "/shipping-policy/", "shipping_text": "Free over 50"}
				p["tax_shipping_notice"] = value
				p["selected_or_first_available_variant"].(map[string]interface{})["tax_shipping_notice"] = value
			}
			out, err := client.RenderPage(workerContext(t), r, page, b)
			if err != nil || strings.Contains(string(out), `href="/shipping-policy/">Free over 50</a>`) != enabled {
				t.Fatalf("%s notice enabled=%v, err=%v", page, enabled, err)
			}
		}
	}
}

func TestDeliveryTimeRendering(t *testing.T) {
	r, _ := reader(t)
	for _, page := range []string{"product", "collection"} {
		for _, enabled := range []bool{true, false} {
			b := bindings()
			p := b["product"].(map[string]interface{})
			if page == "collection" {
				p = b["collection"].(map[string]interface{})["products"].([]interface{})[0].(map[string]interface{})
			}
			if enabled {
				value := map[string]interface{}{"text": "2–3 Werktage", "varies": false}
				p["delivery_time"] = value
				p["selected_or_first_available_variant"].(map[string]interface{})["delivery_time"] = value
			}
			out, err := client.RenderPage(workerContext(t), r, page, b)
			if err != nil || strings.Contains(string(out), "2–3 Werktage") != enabled {
				t.Fatalf("%s delivery enabled=%v, err=%v", page, enabled, err)
			}
		}
	}
}

// The price block (snippets/price.liquid): the selling and struck price, then the unit price, the prior price, the
// tax and shipping note and the delivery time as small lines in that order, each only when present. On the product
// page a line any variant has is drawn for every variant (data-empty when the selected one lacks it), so choosing a
// variant fills it in place; cards draw only what the product has.
func TestPriceBlock(t *testing.T) {
	r, _ := reader(t)
	all := map[string]interface{}{
		"unit_price":          map[string]interface{}{"amount": 4760, "reference": "kg"},
		"lowest_prior_price":  3100,
		"tax_shipping_notice": map[string]interface{}{"tax": "included", "shipping": "calculated", "shipping_url": "/shipping-policy/"},
		"delivery_time":       map[string]interface{}{"text": "2–3 working days", "varies": false},
	}
	order := []string{"data-price", "data-unit-price", "data-prior-price", "data-tax-shipping-notice", "data-delivery-time"}
	block := func(out, marker string) string {
		start := strings.Index(out, marker)
		if start < 0 {
			t.Fatalf("no %s", marker)
		}
		end := strings.Index(out[start:], "</div>")
		if card := strings.Index(out[start:], "</article>"); marker == "pcard-title" && card >= 0 {
			end = card
		}
		return out[start : start+end]
	}
	render := func(page string, values map[string]interface{}, sibling bool) string {
		b := bindings()
		b["consent"] = map[string]interface{}{"mode": "required"}
		p := b["product"].(map[string]interface{})
		if page == "collection" {
			p = b["collection"].(map[string]interface{})["products"].([]interface{})[0].(map[string]interface{})
		}
		v := p["selected_or_first_available_variant"].(map[string]interface{})
		for k, value := range values {
			p[k], v[k] = value, value
		}
		if sibling {
			// Another variant has every line the selected one lacks.
			other := map[string]interface{}{"id": "11", "title": "Large", "price": 3000, "available": true, "options": []interface{}{}}
			for k, value := range all {
				other[k] = value
			}
			p["variants"] = []interface{}{v, other}
		}
		out, err := client.RenderPage(workerContext(t), r, page, b)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}

	for _, page := range []string{"product", "collection"} {
		marker := `data-product-price`
		if page == "collection" {
			marker = "pcard-title"
		}
		html := render(page, all, false)
		priceScript := strings.Index(html, `<script src="price-information.js" defer>`)
		for _, consumer := range []string{"theme.js", "cart.js"} {
			if priceScript < 0 || strings.Index(html, `<script src="`+consumer+`" defer>`) <= priceScript {
				t.Fatalf("%s: price-information.js must load before %s on a consent-required page", page, consumer)
			}
		}
		got := block(html, marker)
		last := -1
		for _, hook := range order {
			at := strings.Index(got, hook)
			if at < last {
				t.Fatalf("%s: %s out of order in %s", page, hook, got)
			}
			last = at
		}
		if strings.Count(got, `class="price-line"`) != 4 || strings.Contains(got, "data-empty") {
			t.Fatalf("%s: want four filled lines: %s", page, got)
		}
		// A real link whose text names it; the struck price says what it is to a screen reader.
		if !strings.Contains(got, `<a href="/shipping-policy/">Shipping may apply</a>`) || !strings.Contains(got, `<span class="visually-hidden">Original price </span>`) {
			t.Fatalf("%s: link or original price label missing: %s", page, got)
		}
		// Each alone, then all off: only what is present.
		for _, hook := range order[1:] {
			only := map[string]interface{}{}
			for k, value := range all {
				if strings.Contains(hook, strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(k, "lowest_"), "_price"), "_", "-")) {
					only[k] = value
				}
			}
			alone := block(render(page, only, false), marker)
			if strings.Count(alone, `class="price-line"`) != 1 || !strings.Contains(alone, hook) {
				t.Fatalf("%s: %s alone: %s", page, hook, alone)
			}
		}
		if off := block(render(page, nil, false), marker); strings.Contains(off, "price-line") {
			t.Fatalf("%s: all off still draws lines: %s", page, off)
		}
	}

	// The selected variant lacks what a sibling has: the product page keeps the lines, empty; a card does not.
	kept := block(render("product", nil, true), `data-product-price`)
	if strings.Count(kept, "data-empty") != 4 {
		t.Fatalf("product page lines are not kept for the sibling: %s", kept)
	}
	// A sale without a usable prior price keeps its struck price and draws no prior line.
	if got := render("product", map[string]interface{}{"lowest_prior_price": nil}, false); strings.Contains(block(got, `data-product-price`), "data-prior-price") {
		t.Fatal("no prior line without a reference")
	}
}

// Every price string the block and its scripts use is in every locale the theme ships.
func TestPriceStringsInEveryLocale(t *testing.T) {
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{"from", "original_price", "lowest_prior_price", "tax_included", "tax_excluded", "tax_final", "shipping_calculated", "shipping_none", "delivery_time", "delivery_varies"}
	count := 0
	for path, body := range files {
		if !strings.HasPrefix(path, "locales/") || strings.HasSuffix(path, ".schema.json") {
			continue
		}
		count++
		var locale struct {
			Products map[string]json.RawMessage `json:"products"`
		}
		if err := json.Unmarshal(body, &locale); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		for _, key := range keys {
			var text string
			if json.Unmarshal(locale.Products[key], &text) != nil || strings.TrimSpace(text) == "" {
				t.Errorf("%s: products.%s is missing", path, key)
			}
		}
	}
	if count < 15 {
		t.Fatalf("%d locales, want the %d the theme ships", count, 15)
	}
}

// withoutPickupPointWords drops a locale's carrier pickup point strings (checkout.pickup_*, order_received.pickup_point,
// customer.order.pickup_point), so the pickup-in-store guard still reads every other word.
func withoutPickupPointWords(t *testing.T, path string, body []byte) []byte {
	t.Helper()
	var tree map[string]map[string]any
	if err := json.Unmarshal(body, &tree); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	for key := range tree["checkout"] {
		if strings.HasPrefix(key, "pickup_") {
			delete(tree["checkout"], key)
		}
	}
	delete(tree["order_received"], "pickup_point")
	if order, ok := tree["customer"]["order"].(map[string]any); ok {
		delete(order, "pickup_point")
	}
	out, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Two product forms on one page (main product and a featured product, or two sections of the same product) keep
// their own radio groups: a shared name lets one form's choice clear the other and leaves the first form unchecked.
func TestVariantRadiosNamedPerForm(t *testing.T) {
	b := bindings()
	p := b["product"].(map[string]interface{})
	p["has_only_default_variant"] = false
	p["options_with_values"] = []interface{}{map[string]interface{}{"name": "Size", "position": 1, "values": []interface{}{"S", "M"}, "selected_value": "S"}}
	section := `{"type": "main-product", "blocks": {"picker": {"type": "_product-variant-picker"}}, "block_order": ["picker"]}`
	html := renderWith(t, map[string][]byte{
		"templates/product.json": []byte(`{"sections": {"first": ` + section + `, "second": ` + section + `}, "order": ["first", "second"]}`),
	}, "product", b)
	names := regexp.MustCompile(`type="radio" name="([^"]+)"`).FindAllStringSubmatch(html, -1)
	if len(names) != 4 {
		t.Fatalf("want 4 radios, got %d", len(names))
	}
	if names[0][1] != names[1][1] || names[2][1] != names[3][1] {
		t.Fatalf("one option's values must share a group within a form: %v", names)
	}
	if names[0][1] == names[2][1] {
		t.Fatalf("two forms share the radio group %q", names[0][1])
	}
	if strings.Count(html, ` checked>`) < 2 {
		t.Fatal("each form checks its selected value")
	}
}

// A featured collection with no collection chosen (a fresh store's home) marks its example cards so catalog.js
// fills them from the all-products listing; a chosen collection never asks for that.
func TestFeaturedCollectionFillsFromAllProducts(t *testing.T) {
	html := renderWith(t, map[string][]byte{
		"templates/index.json": []byte(`{"sections":{"unset":{"type":"featured-collection","settings":{"max_products":2}},"set":{"type":"featured-collection","settings":{"collection":{"kind":"collection","id":"15"},"max_products":2}}},"order":["unset","set"]}`),
	}, "index", bindings())
	if strings.Count(html, `data-fill-products="/shop/"`) != 1 {
		t.Fatalf("only the unset section asks for the store's products")
	}
	if strings.Count(html, "data-placeholder-card") != 2 {
		t.Fatalf("the unset section marks its two example cards")
	}
}

func TestSharingImageFallback(t *testing.T) {
	b := bindings()
	b["shop"].(map[string]interface{})["url"] = "https://shop.test"
	b["canonical_url"] = "https://shop.test/pages/about"
	settings := map[string][]byte{"config/settings_data.json": []byte(`{"current":{"share_image":{"kind":"image","id":"7"}}}`)}
	for _, tc := range []struct{ page, expected string }{{"", "hero"}, {"cover", "cover"}} {
		if tc.page != "" {
			b["page_image"] = image(tc.page)
		}
		html := renderWith(t, settings, "page", b)
		for _, key := range []string{`property="og:image"`, `name="twitter:image"`} {
			if !strings.Contains(html, key+` content="https://media.example.com/`+tc.expected+`.jpg"`) {
				t.Errorf("missing %s for %s", key, tc.expected)
			}
		}
	}
	delete(b, "page_image")
	html := renderWith(t, map[string][]byte{"config/settings_data.json": []byte(`{"current":{}}`)}, "page", b)
	if !strings.Contains(html, `name="twitter:card" content="summary"`) || strings.Contains(html, `property="og:image"`) {
		t.Error("empty share image must use the summary card")
	}
}

// The default pages and section presets open with their heading: no small label
// above it that says the same again. Merchants can still add an eyebrow.
func TestStarterDefaultsHaveNoEyebrows(t *testing.T) {
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	for path, body := range files {
		if path == "blocks/heading.liquid" || strings.HasPrefix(path, "locales/") || strings.HasPrefix(path, "docs/") {
			continue
		}
		if strings.Contains(string(body), `"size": "eyebrow"`) {
			t.Errorf("%s adds an eyebrow by default", path)
		}
	}
	saved := renderWith(t, map[string][]byte{"templates/index.json": []byte(`{"sections":{"a":{"type":"rich-text","blocks":{"e":{"type":"heading","settings":{"heading":"Since 1998","size":"eyebrow","tag":"p"}}},"block_order":["e"]}},"order":["a"]}`)}, "index", bindings())
	if !regexp.MustCompile(`<p class="[^"]*t-eyebrow[^"]*"[^>]*>\s*Since 1998`).MatchString(saved) {
		t.Error("a saved eyebrow is no longer drawn")
	}
}

func TestDigitalPurchasePanel(t *testing.T) {
	b := bindings()
	p := b["product"].(map[string]interface{})
	p["download_summary"] = "<p>Patterns.zip</p>"
	p["description"] = "<p>Patterns.zip</p><p>Original details</p>"
	p["file_only"] = true
	p["single_download"] = true
	html := renderWith(t, nil, "product", b)
	buy := between(html, `class="stack buy-buttons"`, `data-add-to-cart`)
	if !strings.Contains(buy, "Patterns.zip") || strings.Contains(buy, "data-qty-step") || strings.Contains(html, "data-inventory-text>") || !strings.Contains(html, "Original details") || strings.Contains(html, ">Shipping and returns</span>") {
		t.Fatalf("digital product must show file without shipping or quantity: %.260s", buy)
	}
}

func TestBaseCheckoutStartsStandard(t *testing.T) {
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(files["config/settings_data.json"], &doc); err != nil {
		t.Fatal(err)
	}
	if doc["use_theme_checkout"] != false || doc["theme_layout"] != "cards" {
		t.Fatal("Base should offer cards without changing the checkout on install")
	}
}
