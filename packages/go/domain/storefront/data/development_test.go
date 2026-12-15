package data

import "testing"

// The public page request names collections, never product categories: a
// category route or resource reference is refused like any unknown kind.
func TestPageRequestHasNoProductCategories(t *testing.T) {
	if err := ValidatePageRequest(PageDataRequest{Route: Route{Kind: "collection", Path: "lamps", Page: 1}, Refs: []Ref{{Kind: "collection", ID: "5"}}}); err != nil {
		t.Fatalf("collection request: %v", err)
	}
	if err := ValidatePageRequest(PageDataRequest{Route: Route{Kind: "category", Path: "lamps", Page: 1}}); err == nil {
		t.Error("a category route is public")
	}
	if err := ValidatePageRequest(PageDataRequest{Route: Route{Kind: "index"}, Refs: []Ref{{Kind: "category", ID: "5"}}}); err == nil {
		t.Error("a category reference is public")
	}
}
