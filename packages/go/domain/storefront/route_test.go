package storefront

import (
	"net/url"
	"testing"
)

func TestShopifyRoutes(t *testing.T) {
	for _, tc := range []struct{ path, kind, handle string }{
		{"/collections/all", "shop", ""}, {"/products/shirt", "product", "shirt"}, {"/collections/summer", "collection", "summer"},
		{"/pages/our-story", "page", "pages/our-story"}, {"/blogs/journal", "page", "blogs/journal"}, {"/blogs/journal/story", "page", "blogs/journal/story"},
		{"/pages/guide/chair", "metaobject", "guide/chair"},
	} {
		got, redirect, ok := ParseRoute(tc.path, nil)
		if !ok || redirect != "" || got.Kind != tc.kind || got.Path != tc.handle {
			t.Errorf("%s: %+v %q %v", tc.path, got, redirect, ok)
		}
	}
}

func TestNoImplicitLegacyRoutes(t *testing.T) {
	for _, p := range []string{"/our-story", "/our-story/", "/journal", "/journal/story", "/shop", "/shop/", "/product/shirt", "/product/shirt/", "/products/shirt/", "/collections/all/page/2", "/page/2/", "/objects/guide/chair", "/pages/../shop", "/pages//story", "/blogs/a/b/c", "/my-account", "/my-account/", "/checkout/order-pay/1", "/checkout/order-received/1/", "/checkouts/7/thank-you", "/pages", "/blogs", "/products", "/collections/all/", "/account/view-order/7"} {
		if got, redirect, ok := ParseRoute(p, nil); ok || redirect != "" {
			t.Errorf("legacy path %s resolved to %+v %q", p, got, redirect)
		}
	}
}

// Products are grouped by collections only: no route kind names a product
// category, so one renders nothing but the 404 template.
func TestNoCategoryRouteKind(t *testing.T) {
	if got := (Route{Kind: "category", Path: "shirts", Page: 1}).Templates(); len(got) != 1 || got[0] != "404" {
		t.Errorf("templates = %v", got)
	}
	if got := TemplateOf("category"); got != "404" {
		t.Errorf("template of category = %s", got)
	}
}

// Shopper order addresses name the order by its key alone (order-numbers.md).
func TestKeyOnlyOrderRoutes(t *testing.T) {
	key := url.Values{"key": {"wc_order_AbC123"}}
	for _, tc := range []struct {
		path string
		want Route
	}{
		{"/checkouts/thank-you", Route{Kind: "order_received", Key: "wc_order_AbC123", Page: 1}},
		{"/checkouts/pay", Route{Kind: "order_pay", Key: "wc_order_AbC123", Page: 1}},
	} {
		got, redirect, ok := ParseRoute(tc.path, key)
		if !ok || redirect != "" || got != tc.want {
			t.Errorf("%s = %+v %q %v; want %+v", tc.path, got, redirect, ok, tc.want)
		}
	}
	if got, _, ok := ParseRoute("/checkouts/thank-you", url.Values{"key": {"bad key"}}); !ok || got.Key != "" {
		t.Errorf("a malformed key is dropped: %+v", got)
	}
	// The account center opens a customer's order by its number, prefix and suffix included.
	for _, number := range []string{"1001", "MQ-1001-EU"} {
		if got, ok := AccountRoute("orders/" + number); !ok || got.Value != number {
			t.Errorf("orders/%s = %+v %v", number, got, ok)
		}
	}
	if _, ok := AccountRoute("orders/10%2001"); ok {
		t.Error("an order number is letters, digits and hyphens only")
	}
}
