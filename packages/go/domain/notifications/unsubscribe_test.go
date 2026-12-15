package notifications

import (
	"strings"
	"testing"
)

// notifications.md "One-click unsubscribe": the plain header (subscription confirmations only: a review email
// without a one-click URL carries no unsubscribe header), the review page links a one-click URL can be built from,
// and the templates that get nothing.
func TestUnsubscribeHeader(t *testing.T) {
	review := "AbCdEfGhIjKlMnOpQrStUv_-0123456789"
	hex := strings.Repeat("0a", 32)
	for _, tc := range []struct {
		name, template, page, header string
		parsed                       *ReviewPage
	}{
		{"invitation", "review_invitation", "https://shop.example/reviews/#unsubscribe=" + review, "", &ReviewPage{"shop.example", review}},
		{"reminder", "review_reminder", "https://Shop.Example/reviews/#unsubscribe=" + review, "", &ReviewPage{"shop.example", review}},
		{"newsletter keeps its page link only", "subscription_confirmation", "https://shop.example/subscriptions/#unsubscribe=" + hex, "https://shop.example/subscriptions/#unsubscribe=" + hex, nil},
		{"http", "review_invitation", "http://shop.localhost/reviews/#unsubscribe=" + review, "", nil},
		{"port", "review_invitation", "https://shop.example:8443/reviews/#unsubscribe=" + review, "", nil},
		{"query", "review_invitation", "https://shop.example/reviews/?x=1#unsubscribe=" + review, "", nil},
		{"other path", "review_invitation", "https://shop.example/other/#unsubscribe=" + review, "", nil},
		{"extra fragment", "review_invitation", "https://shop.example/reviews/#unsubscribe=" + review + "&x=1", "", nil},
		{"short token", "review_invitation", "https://shop.example/reviews/#unsubscribe=short", "", nil},
		{"credentials", "review_invitation", "https://u:p@shop.example/reviews/#unsubscribe=" + review, "", nil},
		{"unsafe", "review_invitation", "javascript:alert(1)", "", nil},
		{"order email", "customer_completed_order", "https://shop.example/reviews/#unsubscribe=" + review, "", nil},
		{"sign-in code", "customer_code", "https://shop.example/subscriptions/#unsubscribe=" + hex, "", nil},
		{"withdrawal", "customer_withdrawal", "https://shop.example/reviews/#unsubscribe=" + review, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := UnsubscribeHeader(tc.template, tc.page); got != tc.header {
				t.Fatalf("header %q, want %q", got, tc.header)
			}
			got, ok := ParseReviewPage(tc.template, tc.page)
			if ok != (tc.parsed != nil) || (ok && got != *tc.parsed) {
				t.Fatalf("parsed %+v %v, want %+v", got, ok, tc.parsed)
			}
		})
	}
}

// The exact route, and nothing that only resembles it.
func TestOneClickPath(t *testing.T) {
	review := "AbCdEfGhIjKlMnOpQrStUv_-0123456789"
	for path, want := range map[string]bool{
		"/__merqa/unsubscribe/reviews/" + review:                      true,
		"/__merqa/unsubscribe/reviews/" + strings.ToLower(review):     true,
		"/__merqa/unsubscribe/reviews/" + review + "/":                false,
		"/__merqa/unsubscribe/reviews/" + review + "/x":               false,
		"/__merqa/unsubscribe/reviews/" + review[:8] + "/" + review:   false,
		"/__merqa/unsubscribe/reviews/":                               false,
		"/__merqa/unsubscribe/Reviews/" + review:                      false,
		"/__MERQA/UNSUBSCRIBE/reviews/" + review:                      false,
		"/__merqa/unsubscribe/newsletter/" + strings.Repeat("ab", 32): false,
		"/__merqa/unsubscribe/reviews/short":                          false,
		"/__merqa/unsubscribe/":                                       false,
		"/__merqa/unsubscribe-other/reviews/" + review:                false,
	} {
		if OneClickPath(path) != want {
			t.Fatalf("OneClickPath(%q) != %v", path, want)
		}
	}
	if OneClickURL("shop.example", review) != "https://shop.example/__merqa/unsubscribe/reviews/"+review {
		t.Fatal("url")
	}
}
