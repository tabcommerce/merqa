package storefront

import (
	"net/url"
	"sort"
	"strings"
	bridge "tabcommerce.io/domain/storefront/data"
)

var parameters = map[string]string{
	"price": "filter.v.price", "availability": "filter.v.availability", "brand": "filter.p.brand", "tag": "filter.p.tag",
}
var prefixes = map[string]string{
	"option:": "filter.v.option.", "metafield:product:": "filter.p.m.", "metafield:variant:": "filter.v.m.",
}

func parameter(key string) string {
	for k, p := range prefixes {
		if rest, ok := strings.CutPrefix(key, k); ok {
			return p + rest
		}
	}
	return parameters[key]
}

func filterKey(name string) (string, string) {
	for k, p := range parameters {
		if name == p && k != "price" {
			return k, ""
		}
		if k == "price" && (name == p+".gte" || name == p+".lte") {
			return k, name[len(p):]
		}
	}
	for k, p := range prefixes {
		if rest, ok := strings.CutPrefix(name, p); ok && rest != "" {
			if k == "option:" {
				return k + rest, ""
			}
			parts := strings.Split(rest, ".")
			if len(parts) == 2 {
				return k + rest, ""
			}
			if len(parts) == 3 && (parts[2] == "gte" || parts[2] == "lte") {
				return k + strings.Join(parts[:2], "."), "." + parts[2]
			}
		}
	}
	// Keep malformed conditions for the catalog validator to reject.
	return "!", ""
}

func selections(name string, values []string, options []bridge.FacetValue) []string {
	if len(values) == 1 {
		for _, v := range options {
			if sameSelection(name, v.Value, values[0]) {
				return values
			}
		}
		return strings.Split(values[0], ",")
	}
	return values
}

func CatalogQuery(query url.Values) bridge.ProductQuery {
	fields := map[string]*bridge.ProductFilter{}
	for name, values := range query {
		prefix, _, ok := strings.Cut(name, ".")
		if !ok || (prefix != "filter" && prefix != "min" && prefix != "max") {
			continue
		}
		key, bound := filterKey(name)
		if bound != "" && len(values) != 1 {
			key = "!"
		}
		if fields[key] == nil {
			fields[key] = &bridge.ProductFilter{Key: key}
		}
		switch bound {
		case ".gte":
			fields[key].Min = query.Get(name)
		case ".lte":
			fields[key].Max = query.Get(name)
		default:
			fields[key].Values = values
		}
	}
	out := bridge.ProductQuery{Search: query.Get("q"), Sort: sortBy(query)}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		f := fields[key]
		if len(f.Values) > 0 || f.Min != "" || f.Max != "" {
			out.Filters = append(out.Filters, *f)
		}
	}
	return out
}

// sortBy is the shopper's sort_by when it is a known order other than the
// default; unknown values fall back to the default, as on Shopify.
func sortBy(query url.Values) string {
	value := query.Get("sort_by")
	for _, option := range bridge.SortOptions {
		if option.Value == value && value != "manual" {
			return value
		}
	}
	return ""
}

func FilteredCollection(c bridge.Collection, query url.Values) map[string]interface{} {
	out := CollectionDrop(c)
	facets := make([]interface{}, 0, len(c.Facets))
	kept := url.Values{}
	for key, values := range query {
		if key == "q" || strings.HasPrefix(key, "filter.") {
			kept[key] = values
		}
	}
	// A chosen sort follows every filter, clear and page link.
	current := sortBy(query)
	if current != "" {
		kept.Set("sort_by", current)
	}
	clear := url.Values{}
	for _, key := range []string{"q", "sort_by"} {
		if values, ok := kept[key]; ok {
			clear[key] = values
		}
	}
	out["filters_clear_url"] = catalogFilterURL(c.URL, clear)
	out["has_active_filters"] = len(CatalogQuery(kept).Filters) > 0
	for _, f := range c.Facets {
		values := make([]interface{}, 0, len(f.Values))
		name := parameter(f.Key)
		selectedMin := query.Get(name + ".gte")
		selectedMax := query.Get(name + ".lte")
		facetActive := selectedMin != "" || selectedMax != ""
		chosen := selections(name, query[name], f.Values)
		for _, v := range f.Values {
			active := false
			for _, selected := range chosen {
				if sameSelection(name, selected, v.Value) {
					active = true
				}
			}
			if active {
				facetActive = true
			}
			values = append(values, map[string]interface{}{"value": v.Value, "label": v.Label, "count": v.Count, "active": active, "url_to_remove": catalogFilterURL(c.URL, removeFilterValue(kept, name, v.Value, chosen))})
		}
		removed := cloneFilterQuery(kept)
		removed.Del(name)
		removed.Del(name + ".gte")
		removed.Del(name + ".lte")
		isPrice := f.Type == "price"
		facets = append(facets, map[string]interface{}{"key": f.Key, "label": f.Label, "type": f.Type, "is_price": isPrice, "active": facetActive, "values": values, "param_name": name, "min_name": name + ".gte", "max_name": name + ".lte", "min": f.Min, "max": f.Max, "selected_min": selectedMin, "selected_max": selectedMax, "truncated": f.Truncated, "url_to_remove": catalogFilterURL(c.URL, removed)})
	}
	out["filters"] = facets
	out["search"] = query.Get("q")
	options := make([]interface{}, 0, len(bridge.SortOptions))
	for _, option := range bridge.SortOptions {
		options = append(options, map[string]interface{}{"value": option.Value, "name": option.Name})
	}
	if current == "" {
		current = "manual"
	}
	out["sort_options"] = options
	out["sort_by"] = current
	out["default_sort_by"] = "manual"
	pagination := out["pagination"].(map[string]interface{})
	if encoded := kept.Encode(); encoded != "" {
		for _, key := range []string{"next_url", "previous_url"} {
			if target, ok := pagination[key].(string); ok && target != "" {
				sep := "?"
				if strings.Contains(target, "?") {
					sep = "&"
				}
				pagination[key] = target + sep + encoded
			}
		}
	}
	return out
}

func catalogFilterURL(base string, query url.Values) string {
	if encoded := query.Encode(); encoded != "" {
		return base + "?" + encoded
	}
	return base
}
func cloneFilterQuery(query url.Values) url.Values {
	out := url.Values{}
	for key, values := range query {
		out[key] = append([]string(nil), values...)
	}
	return out
}
func removeFilterValue(query url.Values, key, value string, chosen []string) url.Values {
	out := cloneFilterQuery(query)
	out.Del(key)
	for _, selected := range chosen {
		if !sameSelection(key, selected, value) {
			out.Add(key, selected)
		}
	}
	return out
}
func sameSelection(name, a, b string) bool {
	return a == b || strings.HasPrefix(name, "filter.v.option.") && strings.EqualFold(a, b)
}
