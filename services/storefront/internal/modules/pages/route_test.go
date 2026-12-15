package pages

import (
	"net/url"
	"testing"
)

func TestParseRoute(t *testing.T) {
	for _, tc := range []struct {
		path, query string
		want        Route
		redirect    string
		ok          bool
	}{
		{"/", "", Route{Kind: "index", Page: 1}, "", true},
		{"/products/linen-shirt", "variant=12", Route{Kind: "product", Path: "linen-shirt", Page: 1, Variant: "12"}, "", true},
		{"/products/linen-shirt", "variant=x", Route{Kind: "product", Path: "linen-shirt", Page: 1}, "", true},
		{"/product-category/home/", "", Route{}, "", false},
		{"/product-category/home/kitchen/page/3/", "", Route{}, "", false},
		{"/collections/summer", "", Route{Kind: "collection", Path: "summer", Page: 1}, "", true},
		{"/collections/summer", "page=2", Route{Kind: "collection", Path: "summer", Page: 2}, "", true},
		{"/collections/all", "page=2", Route{Kind: "shop", Page: 2}, "", true},
		{"/about/team/", "", Route{}, "", false},
		{"/search", "q=linen", Route{Kind: "search", Page: 1}, "", true},
		{"/search", "q=linen&page=2", Route{Kind: "search", Page: 2}, "", true},
		{"/search/more/", "", Route{}, "", false},
		{"/about", "a=1", Route{}, "", false},
		{"/about//x/", "", Route{}, "", false},
		{"/favicon.ico", "", Route{}, "", false},
		{"/cart", "", Route{Kind: "cart", Page: 1}, "", true},
		{"/blogs/journal", "page=2", Route{Kind: "page", Path: "blogs/journal", Page: 2}, "", true},
		{"/2026/10/18/hello-world/", "", Route{}, "", false},
		{"/cart/page/2/", "", Route{}, "", false},
		{"/checkout", "", Route{Kind: "checkout", Page: 1}, "", true},
		{"/checkout/order-received/7/", "key=wc_order_x", Route{}, "", false},
		{"/checkout/other/7/", "", Route{}, "", false},
		{"/checkout/order-pay/7/", "pay_for_order=true&key=wc_order_x", Route{}, "", false},
		{"/checkout/order-pay/7/", "key=<x>", Route{}, "", false},
		{"/checkout/order-pay/x/", "", Route{}, "", false},
		{"/checkout/page/2/", "", Route{}, "", false},
		{"/account", "", Route{Kind: "account", Page: 1}, "", true},
		{"/account/login", "key=k&login=ann", Route{Kind: "account", Path: "login", Page: 1}, "", true},
		{"/account/logout", "", Route{Kind: "account", Path: "logout", Page: 1}, "", true},
		{"/account/orders", "", Route{Kind: "account", Path: "orders", Page: 1}, "", true},
		{"/account/orders", "page=3", Route{Kind: "account", Path: "orders", Page: 3}, "", true},
		{"/account/orders", "page=0", Route{}, "", false},
		{"/account/orders/42", "", Route{Kind: "account", Path: "orders", Page: 1, Value: "42"}, "", true},
		{"/account/view-order", "", Route{}, "", false},
		{"/account/orders/x", "", Route{}, "", false},
		{"/account/addresses", "", Route{Kind: "account", Path: "addresses", Page: 1}, "", true},
		{"/account/wishlist", "products=1,2", Route{Kind: "account", Path: "wishlist", Page: 1}, "", true},
		{"/account/wishlist/2", "", Route{}, "", false},
		{"/account/addresses/shipping", "", Route{Kind: "account", Path: "addresses", Page: 1, Value: "shipping"}, "", true},
		{"/account/addresses/other", "", Route{}, "", false},
		{"/account/profile", "", Route{Kind: "account", Path: "profile", Page: 1}, "", true},
		{"/account/logout/x", "", Route{}, "", false},
		{"/account/downloads", "", Route{}, "", false},
		{"/account/page/2", "", Route{}, "", false},
		{"/<script>/", "", Route{}, "", false},
	} {
		q, _ := url.ParseQuery(tc.query)
		got, redirect, ok := ParseRoute(tc.path, q)
		if got != tc.want || redirect != tc.redirect || ok != tc.ok {
			t.Errorf("%s?%s = %+v %q %v; want %+v %q %v", tc.path, tc.query, got, redirect, ok, tc.want, tc.redirect, tc.ok)
		}
	}
}

func TestParseRouteOrderReceived(t *testing.T) {
	for _, tc := range []struct{ path, key, want string }{
		{"/checkouts/thank-you", "wc_order_AbC123", "wc_order_AbC123"}, {"/checkouts/thank-you", "", ""}, {"/checkouts/pay", "<x>", ""},
	} {
		got, redirect, ok := ParseRoute(tc.path, url.Values{"key": {tc.key}})
		if !ok || redirect != "" || got.Key != tc.want || got.Order != "" {
			t.Errorf("%s: %+v", tc.path, got)
		}
	}
}
func TestRecoveryRoute(t *testing.T) {
	r, _, ok := ParseRoute("/checkouts/recover/71", nil)
	if !ok || r.Kind != "recovery" || r.Order != "71" {
		t.Fatal(r)
	}
}
