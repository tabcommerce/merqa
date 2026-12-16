package starter_test

import (
	"strings"
	"testing"

	"tabcommerce.io/themeproto/refs"
	"tabcommerce.io/themeproto/values"
)

func footerBindings() values.Bindings {
	b := bindings()
	shop := b["shop"].(map[string]interface{})
	shop["policies"] = []interface{}{
		map[string]interface{}{"type": "shipping", "title": "Delivery", "url": "/pages/delivery/"},
		map[string]interface{}{"type": "returns", "title": "Returns", "url": "/pages/returns/"},
		map[string]interface{}{"type": "refund", "title": "Refunds", "url": "/pages/returns/"},
		map[string]interface{}{"type": "privacy", "title": "Privacy", "url": "/pages/privacy/"},
	}
	b["routes"] = map[string]interface{}{"root_url": "/", "all_products_url": "/shop/", "search_url": "/search/", "cart_url": "/cart/", "account_url": "/account", "account_addresses_url": "/account/addresses", "account_profile_url": "/account/profile"}
	return b
}

// footerColumn is the footer column under the heading.
func footerColumn(html, heading string) string {
	footer := between(html, `<footer class="site-footer"`, "</footer>")
	return between(footer, `aria-label="`+heading+`"`, "</nav>")
}

// Customer care answers delivery and return questions from the store's own policy pages, then
// the account; legal pages stay in the bottom bar, and nothing is listed twice.
func TestFooterCustomerCareListsShippingReturnsAndAccount(t *testing.T) {
	html := renderWith(t, nil, "page", footerBindings())
	care := footerColumn(html, "Customer care")
	if care == "" {
		t.Fatal("no Customer care column")
	}
	want := []string{`href="/pages/delivery/">Delivery<`, `href="/pages/returns/">Returns<`, `href="/account">Orders<`, `href="/account/addresses">Addresses<`, `href="/account/profile">Account details<`}
	last := -1
	for _, w := range want {
		at := strings.Index(care, w)
		if at < 0 {
			t.Errorf("Customer care lacks %s", w)
			continue
		}
		if at < last {
			t.Errorf("Customer care lists %s out of order", w)
		}
		last = at
	}
	if strings.Count(care, `href="/pages/returns/"`) != 1 {
		t.Error("a returns page linked as two policies is listed twice")
	}
	if strings.Contains(care, "/pages/privacy/") || strings.Contains(care, "Refunds") {
		t.Errorf("Customer care lists more than shipping and returns: %s", care)
	}
	if strings.Contains(html, "Thoughtfully curated essentials") {
		t.Error("the footer still prints the generic about text")
	}
}

// A customer care menu comes first; its links are not repeated by the service links.
func TestFooterCustomerCareMenuKeepsServiceLinks(t *testing.T) {
	b := footerBindings()
	b[refs.ResourcesBinding] = map[string]interface{}{
		"menu:care": map[string]interface{}{"id": "care", "title": "Help", "links": []interface{}{
			map[string]interface{}{"title": "Shipping and returns", "url": "/pages/returns/", "links": []interface{}{}},
			map[string]interface{}{"title": "Contact", "url": "/pages/contact/", "links": []interface{}{}},
		}},
	}
	files := map[string][]byte{"sections/footer-group.json": []byte(`{"type":"footer","name":"Footer","sections":{"footer":{"type":"footer","blocks":{
		"care":{"type":"menu","settings":{"heading":"Customer care","menu":{"kind":"menu","id":"care"},"service_links":true}}},"block_order":["care"]}},"order":["footer"]}`)}
	care := footerColumn(renderWith(t, files, "page", b), "Customer care")
	if !strings.Contains(care, ">Shipping and returns<") || !strings.Contains(care, ">Contact<") {
		t.Fatalf("the menu links are missing: %s", care)
	}
	if strings.Index(care, ">Contact<") > strings.Index(care, ">Delivery<") || strings.Index(care, ">Delivery<") > strings.Index(care, ">Orders<") {
		t.Errorf("Customer care order: menu, policies, account: %s", care)
	}
	if strings.Count(care, `href="/pages/returns/"`) != 1 {
		t.Error("the returns page is listed twice")
	}

	// Without service links a menu stays exactly as the merchant built it.
	files["sections/footer-group.json"] = []byte(strings.Replace(string(files["sections/footer-group.json"]), `"service_links":true`, `"service_links":false`, 1))
	care = footerColumn(renderWith(t, files, "page", b), "Customer care")
	if strings.Contains(care, "Delivery") || strings.Contains(care, "Orders") {
		t.Errorf("service links were added while off: %s", care)
	}
}

func TestStandaloneFooterBrandKeepsPairedMenusAndLocalCopy(t *testing.T) {
	b := footerBindings()
	b["shop"].(map[string]any)["brand"] = map[string]any{"short_description": "Global copy"}
	files := map[string][]byte{"sections/footer-group.json": []byte(`{"type":"footer","name":"Footer","sections":{"footer":{"type":"footer","settings":{"columns":4},"blocks":{
		"brand":{"type":"footer-brand","settings":{"text":"Local copy"}},
		"shop":{"type":"menu"},"care":{"type":"menu"},"signup":{"type":"email-signup"}},
		"block_order":["brand","shop","care","signup"]}},"order":["footer"]}`)}
	footer := between(renderWith(t, files, "page", b), `<footer class="site-footer"`, "</footer>")
	for _, want := range []string{"--cols: 6;", "--cols-mobile: 2;", `lg:col-span-2" role="group"`, "Local copy"} {
		if !strings.Contains(footer, want) {
			t.Errorf("standalone footer brand lacks %s", want)
		}
	}
}

// Without local copy the brand column falls back to Settings › Brand.
func TestFooterBrandDescriptionComesFromTheStore(t *testing.T) {
	b := footerBindings()
	html := renderWith(t, nil, "page", b)
	brand := between(html, `aria-label="About our store"`, "<nav")
	if brand == "" || !strings.Contains(brand, "Demo &amp; Co") {
		t.Fatalf("no brand column: %s", brand)
	}
	if strings.Contains(brand, "<p>") {
		t.Errorf("a store without a description shows one: %s", brand)
	}
	b["shop"].(map[string]interface{})["brand"] = map[string]interface{}{"short_description": "Oak chairs & linen <covers>, made to order."}
	html = renderWith(t, nil, "page", b)
	if !strings.Contains(html, "Oak chairs &amp; linen &lt;covers&gt;, made to order.") {
		t.Error("the brand's short description is missing or unescaped")
	}
}
