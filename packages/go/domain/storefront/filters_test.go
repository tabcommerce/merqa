package storefront_test

import (
	"encoding/json"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
)

func TestSearchFilterPagination(t *testing.T) {
	query := url.Values{"q": {"亚麻 & cotton"}, "filter.p.m.custom.material": {"棉 & 麻", "A+B"}, "filter.p.m.custom.density.gte": {"-12345678901234567890123456.123456789012"}, "page": {"2"}}
	request := storefront.CatalogQuery(query)
	if request.Search != query.Get("q") || len(request.Filters) != 2 || request.Filters[0].Min != query.Get("filter.p.m.custom.density.gte") || !reflect.DeepEqual(request.Filters[1].Values, query["filter.p.m.custom.material"]) {
		t.Fatalf("query lost exact values: %#v", request)
	}
	var page data.PageData
	if err := json.Unmarshal([]byte(`{"shop":{"url_prefix":"/de"},"collection":{"id":"7","url":"/collections/linen","page":2,"pages":3,"product_count":60,"products":[],"filters_available":true,"results_limited":true,"results_limit":1000,"facets":[{"key":"metafield:product:custom.material","label":"Material","type":"text","truncated":true,"values":[{"value":"棉 & 麻","label":"棉 & 麻","count":12}]}]}}`), &page); err != nil {
		t.Fatal(err)
	}
	bindings, _ := storefront.Bindings(&page, storefront.Route{Kind: "search", Page: 2}, "search", "http://store.test", "/de/search", query)
	collection := bindings["collection"].(map[string]interface{})
	for _, direction := range []string{"next_url", "previous_url"} {
		target := collection["pagination"].(map[string]interface{})[direction].(string)
		parsed, err := url.Parse(target)
		if err != nil || parsed.Query().Get("q") != query.Get("q") || !reflect.DeepEqual(parsed.Query()["filter.p.m.custom.material"], query["filter.p.m.custom.material"]) || parsed.Query().Get("filter.p.m.custom.density.gte") != query.Get("filter.p.m.custom.density.gte") || parsed.Path != "/de/search" || parsed.Query().Get("page") != map[string]string{"next_url": "3", "previous_url": ""}[direction] {
			t.Fatalf("pagination lost query or retained stale page: %s", target)
		}
	}
	search := bindings["search"].(map[string]interface{})
	if !reflect.DeepEqual(search["filters"], collection["filters"]) || search["filters_available"] != true || search["results_limited"] != true || search["results_limit"] != 1000 {
		t.Fatalf("search dropped facets/capacity: %#v", search)
	}
	filters := search["filters"].([]interface{})
	facet := filters[0].(map[string]interface{})
	values := facet["values"].([]interface{})
	if facet["truncated"] != true || values[0].(map[string]interface{})["active"] != true || values[0].(map[string]interface{})["count"] != 12 {
		t.Fatal("selection/count/truncation lost")
	}
}

func TestFilterRemovalPreservesOtherSelections(t *testing.T) {
	const text = "filter.p.m.custom.material"
	const rangeKey = "filter.p.m.custom.density"
	query := url.Values{"q": {"棉 & linen"}, text: {"", "A+B"}, rangeKey + ".gte": {"-12345678901234567890123456.123456789012"}, rangeKey + ".lte": {"0.125"}, "page": {"7"}}
	var collection data.Collection
	if err := json.Unmarshal([]byte(`{"id":"7","url":"/de/search","page":7,"pages":8,"products":[],"facets":[{"key":"metafield:product:custom.material","label":"Material","type":"text","values":[{"value":"","label":"","count":1},{"value":"A+B","label":"A+B","count":3}]},{"key":"metafield:product:custom.density","label":"Density","type":"number","min":"-12345678901234567890123456.123456789012","max":"0.125","values":[]}]}`), &collection); err != nil {
		t.Fatal(err)
	}
	got := storefront.FilteredCollection(collection, query)
	checkURL := func(raw any, want url.Values) {
		t.Helper()
		target, ok := raw.(string)
		if !ok {
			t.Fatalf("missing removal URL: %v", raw)
		}
		parsed, err := url.Parse(target)
		if err != nil || parsed.Path != "/de/search" || !reflect.DeepEqual(parsed.Query(), want) {
			t.Fatalf("removal URL %q, want base path and %v", target, want)
		}
	}
	checkURL(got["filters_clear_url"], url.Values{"q": query["q"]})
	facets := got["filters"].([]interface{})
	values := facets[0].(map[string]interface{})["values"].([]interface{})
	blank := values[0].(map[string]interface{})
	if blank["active"] != true {
		t.Fatal("empty selection must stay active")
	}
	checkURL(blank["url_to_remove"], url.Values{"q": query["q"], text: {"A+B"}, rangeKey + ".gte": query[rangeKey+".gte"], rangeKey + ".lte": query[rangeKey+".lte"]})
	checkURL(values[1].(map[string]interface{})["url_to_remove"], url.Values{"q": query["q"], text: {""}, rangeKey + ".gte": query[rangeKey+".gte"], rangeKey + ".lte": query[rangeKey+".lte"]})
	checkURL(facets[1].(map[string]interface{})["url_to_remove"], url.Values{"q": query["q"], text: query[text]})
	if !reflect.DeepEqual(query[text], []string{"", "A+B"}) || query.Get("page") != "7" {
		t.Fatal("building links mutated the request")
	}
	request := storefront.CatalogQuery(query)
	if !reflect.DeepEqual(request.Filters[1].Values, []string{"", "A+B"}) {
		t.Fatalf("empty exact text lost: %#v", request.Filters)
	}
}

// Shopify sort_by: a known order is sent to the catalog and kept on every
// filter, clear and page link; unknown values fall back to the default.
func TestSortByFollowsCatalogLinks(t *testing.T) {
	query := url.Values{"sort_by": {"price-ascending"}, "filter.v.option.color": {"navy"}}
	if got := storefront.CatalogQuery(query).Sort; got != "price-ascending" {
		t.Fatalf("sort %q", got)
	}
	if got := storefront.CatalogQuery(url.Values{"sort_by": {"random"}}).Sort; got != "" {
		t.Fatalf("unknown sort sent: %q", got)
	}
	c := data.Collection{URL: "/shop/", Page: 1, Pages: 2, Facets: []data.Facet{{Key: "option:color", Label: "Color", Values: []data.FacetValue{{Value: "navy", Label: "Navy", Count: 1}}}}}
	out := storefront.FilteredCollection(c, query)
	if out["sort_by"] != "price-ascending" || out["default_sort_by"] != "manual" || len(out["sort_options"].([]interface{})) != 8 {
		t.Fatalf("sort drops %v %v", out["sort_by"], out["sort_options"])
	}
	next := out["pagination"].(map[string]interface{})["next_url"].(string)
	if !strings.Contains(next, "sort_by=price-ascending") || !strings.Contains(out["filters_clear_url"].(string), "sort_by=price-ascending") {
		t.Fatalf("links lose the sort: %s %s", next, out["filters_clear_url"])
	}
	if storefront.FilteredCollection(c, url.Values{})["sort_by"] != "manual" {
		t.Fatal("default sort")
	}
}

func TestStandardAndPriceFilterDrops(t *testing.T) {
	query := url.Values{
		"filter.v.availability": {"1"},
		"filter.v.price.gte":    {"10"},
		"filter.v.price.lte":    {"50"},
		"filter.p.brand":        {"atelier"},
		"filter.p.tag":          {"summer"},
	}
	req := storefront.CatalogQuery(query)
	if len(req.Filters) != 4 {
		t.Fatalf("expected 4 standard filters, got %#v", req.Filters)
	}
	var priceReq *data.ProductFilter
	for i := range req.Filters {
		if req.Filters[i].Key == "price" {
			priceReq = &req.Filters[i]
		}
	}
	if priceReq == nil || priceReq.Min != "10" || priceReq.Max != "50" {
		t.Fatalf("price filter bounds lost: %#v", priceReq)
	}
	c := data.Collection{
		URL: "/collections/all", Page: 1, Pages: 2,
		Facets: []data.Facet{
			{Key: "availability", Label: "Availability", Type: "text", Values: []data.FacetValue{{Value: "1", Label: "In stock", Count: 4}}},
			{Key: "price", Label: "Price", Type: "price", Min: "10.00", Max: "80.00"},
			{Key: "brand", Label: "Brand", Type: "text", Values: []data.FacetValue{{Value: "atelier", Label: "Atelier", Count: 2}}},
			{Key: "tag", Label: "Tags", Type: "text", Values: []data.FacetValue{{Value: "summer", Label: "Summer", Count: 2}}},
		},
	}
	out := storefront.FilteredCollection(c, query)
	if out["has_active_filters"] != true {
		t.Fatal("expected active standard filters")
	}
	facets := out["filters"].([]interface{})
	price := facets[1].(map[string]interface{})
	if price["min_name"] != "filter.v.price.gte" || price["max_name"] != "filter.v.price.lte" || price["type"] != "price" || price["is_price"] != true || price["active"] != true || price["min"] != "10.00" || price["max"] != "80.00" || price["selected_min"] != "10" || price["selected_max"] != "50" {
		t.Fatalf("price facet drop mismatch: %#v", price)
	}
	removePrice := price["url_to_remove"].(string)
	if strings.Contains(removePrice, "price.gte") || strings.Contains(removePrice, "price.lte") || !strings.Contains(removePrice, "filter.v.availability=1") {
		t.Fatalf("unexpected price removal url: %s", removePrice)
	}
}

func TestOptionFilterLinks(t *testing.T) {
	q := url.Values{"filter.v.option.color": {"red,blue"}, "filter.v.m.x.y": {"a,b", "c"}}
	filters := storefront.CatalogQuery(q).Filters
	if len(filters) != 2 || filters[1].Key != "option:color" || filters[1].Values[0] != "red,blue" || filters[0].Values[0] != "a,b" {
		t.Fatal(filters)
	}
	c := data.Collection{URL: "/de/shop/", Facets: []data.Facet{{Key: "option:color", Type: "list", Values: []data.FacetValue{{Value: "Red"}}}}}
	f := storefront.FilteredCollection(c, q)["filters"].([]any)[0].(map[string]any)
	v := f["values"].([]any)[0].(map[string]any)
	if v["active"] != true || !strings.Contains(v["url_to_remove"].(string), "color=blue") {
		t.Fatal(v)
	}
}

func TestEmptyBoundsAndLiteralComma(t *testing.T) {
	const name = "filter.v.option.颜色 类型"
	q := url.Values{name: {"Red, dark"}, "filter.v.price.gte": {""}, "filter.p.m.x.n.lte": {""}}
	req := storefront.CatalogQuery(q)
	if len(req.Filters) != 1 || req.Filters[0].Key != "option:颜色 类型" || !reflect.DeepEqual(req.Filters[0].Values, []string{"Red, dark"}) {
		t.Fatal(req.Filters)
	}
	c := data.Collection{URL: "/shop/", Facets: []data.Facet{{Key: "option:颜色 类型", Type: "list", Values: []data.FacetValue{{Value: "Red, dark"}, {Value: "Red"}}}}}
	f := storefront.FilteredCollection(c, q)["filters"].([]any)[0].(map[string]any)
	vs := f["values"].([]any)
	if f["param_name"] != name || vs[0].(map[string]any)["active"] != true || vs[1].(map[string]any)["active"] != false || strings.Contains(vs[0].(map[string]any)["url_to_remove"].(string), "dark") {
		t.Fatal(f)
	}
}
