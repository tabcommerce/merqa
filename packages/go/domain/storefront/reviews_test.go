package storefront_test

import (
	"strings"
	"testing"

	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/domain/storefront/sample"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/rendertest"
	themevalues "tabcommerce.io/themeproto/values"
)

func TestProductReviewsDropAndLiquidRendering(t *testing.T) {
	// 1. Safe empty defaults when Bridge omits reviews (older Bridge compatibility).
	empty := storefront.ProductDrop(data.Product{ID: "42", Title: "Plain Mug", InStock: true}, "")
	emptyReviews, ok := empty["reviews"].(map[string]interface{})
	if !ok {
		t.Fatalf("product.reviews missing on legacy product drop: %#v", empty["reviews"])
	}
	if emptyReviews["average"] != 0.0 || emptyReviews["count"] != 0 || emptyReviews["total"] != 0 || emptyReviews["page"] != 1 || emptyReviews["pages"] != 0 || emptyReviews["allowed"] != false {
		t.Fatalf("unexpected empty reviews defaults: %#v", emptyReviews)
	}
	if emptyReviews["write_url"] != "/reviews/?product=42" {
		t.Fatalf("write_url = %#v, want /reviews/?product=42", emptyReviews["write_url"])
	}
	emptyCounts, ok := emptyReviews["rating_counts"].(map[string]interface{})
	if !ok || emptyCounts["1"] != 0 || emptyCounts["5"] != 0 {
		t.Fatalf("unexpected empty rating_counts: %#v", emptyReviews["rating_counts"])
	}
	if items, ok := emptyReviews["items"].([]interface{}); !ok || len(items) != 0 {
		t.Fatalf("unexpected empty items: %#v", emptyReviews["items"])
	}

	// 2. Full product reviews drop and Liquid rendering (no metafields mapping).
	product := data.Product{
		ID: "77", Slug: "ceramic-cup", URL: "/products/ceramic-cup", Title: "Ceramic Cup", InStock: true,
		Reviews: &data.ProductReviews{
			Average:      4.5,
			Count:        2,
			Total:        2,
			Page:         1,
			Pages:        1,
			RatingCounts: map[string]int{"5": 1, "4": 1},
			Allowed:      true,
			Items: []data.ProductReview{{
				ID: 10, ProductID: 77, ProductName: "Ceramic Cup", Reviewer: "Alice", Text: "Solid glaze.",
				Rating: 5, Verified: true, CreatedAt: "2026-11-22 10:00:00",
				Media:   []data.ProductReviewMedia{{ID: 99, MIME: "image/jpeg", Name: "cup.jpg", Size: 1200, URL: "https://shop.test/media/99"}},
				Replies: []data.ProductReviewReply{{ID: 11, Reviewer: "Atelier", Text: "Thank you!"}},
			}},
		},
	}
	drop := storefront.ProductDrop(product, "")
	routes := storefront.RoutesDrop("/fr", "collections/all")
	if routes["reviews_url"] != "/reviews/" {
		t.Fatalf("routes.reviews_url = %#v, want /reviews/", routes["reviews_url"])
	}

	files := themeproto.OverlayReader{Base: themeproto.FSReader{}, Files: map[string][]byte{
		"layout/theme.liquid":         []byte(`{{ content_for_layout }}`),
		"templates/product.json":      []byte(`{"sections":{"main":{"type":"main"}},"order":["main"]}`),
		"sections/main.liquid":        []byte(`<div data-avg="{{ product.reviews.average }}" data-count="{{ product.reviews.count }}" data-5="{{ product.reviews.rating_counts['5'] }}" data-1="{{ product.reviews.rating_counts['1'] }}" data-allowed="{{ product.reviews.allowed }}" data-write="{{ product.reviews.write_url }}" data-route="{{ routes.reviews_url }}">{% for rev in product.reviews.items %}<article>{{ rev.reviewer }}:{{ rev.rating }}:{{ rev.verified }}:{{ rev.text }}:{{ rev.media.first.url }}:{{ rev.replies.first.text }}</article>{% endfor %}</div>{% schema %}{"name":"Main"}{% endschema %}`),
		"config/settings_schema.json": []byte(`[]`),
		"config/settings_data.json":   []byte(`{"current":{}}`),
	}}
	ctx := client.WithExecutor(t.Context(), rendertest.New(t).Run)
	bindings := themevalues.Bindings{"product": drop, "routes": routes}
	html, err := client.RenderPage(ctx, files, "product", bindings)
	if err != nil {
		t.Fatalf("render failed: %v", err)
	}
	got := string(html)
	for _, want := range []string{
		`data-avg="4.5"`,
		`data-count="2"`,
		`data-5="1"`,
		`data-1="0"`,
		`data-allowed="true"`,
		`data-write="/reviews/?product=77"`,
		`data-route="/reviews/"`,
		`<article>Alice:5:true:Solid glaze.:https://shop.test/media/99:Thank you!</article>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rendered HTML missing %q:\n%s", want, got)
		}
	}

	// 3. Sample product includes deterministic sample reviews for local theme dev.
	sp := sample.Product("")
	if sp.Reviews == nil || sp.Reviews.Count < 1 || len(sp.Reviews.Items) < 1 || !sp.Reviews.Allowed {
		t.Fatalf("sample.Product lacks deterministic reviews: %#v", sp.Reviews)
	}
}
