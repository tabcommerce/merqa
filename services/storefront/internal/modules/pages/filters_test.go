package pages

import (
	"net/url"
	"testing"

	"tabcommerce.io/domain/storefront/data"
)

func TestCatalogQueryPreservesMultiSelectAndRanges(t *testing.T) {
	q := url.Values{"filter.p.m.custom.material": {"Cotton", "Wool"}, "filter.p.m.custom.weight.gte": {"10"}, "filter.p.m.custom.weight.lte": {"20"}, "q": {"linen"}}
	got := catalogQuery(q)
	if got.Search != "linen" || len(got.Filters) != 2 || len(got.Filters[0].Values) != 2 || got.Filters[1].Min != "10" {
		t.Fatalf("query %#v", got)
	}
	c := data.Collection{URL: "/shop/", Page: 1, Pages: 3, Facets: []data.Facet{{Key: "metafield:product:custom.material", Label: "Material", Type: "text", Values: []data.FacetValue{{Value: "Cotton", Label: "Cotton", Count: 2}}}}}
	drop := filteredCollection(c, q)
	next := drop["pagination"].(map[string]interface{})["next_url"].(string)
	parsed, _ := url.Parse(next)
	if parsed.Query().Get("q") != "linen" || len(parsed.Query()["filter.p.m.custom.material"]) != 2 {
		t.Fatalf("pagination lost filters: %s", next)
	}
	f := drop["filters"].([]interface{})[0].(map[string]interface{})
	if !f["values"].([]interface{})[0].(map[string]interface{})["active"].(bool) {
		t.Fatal("selected filter not retained")
	}
}
