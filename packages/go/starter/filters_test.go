package starter_test

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// facet is one collection.filters[] entry in the shape packages/contracts/theme-development.md
// gives themes ("Collection and search filters"); fields override or add to it.
func facet(key, typ, param string, fields map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{
		"key": key, "label": key, "type": typ, "is_price": false, "active": false, "values": []interface{}{},
		"param_name": param, "min_name": param + ".gte", "max_name": param + ".lte",
		"min": "", "max": "", "selected_min": "", "selected_max": "", "truncated": false, "url_to_remove": "/collections/shirts/",
	}
	for k, v := range fields {
		out[k] = v
	}
	return out
}

func facetValue(value, label string, count int, active bool) map[string]interface{} {
	return map[string]interface{}{"value": value, "label": label, "count": count, "active": active, "url_to_remove": "/collections/shirts/?without=" + value}
}

// renderFilters renders the starter's collection page, or its search page, with these filters.
func renderFilters(t *testing.T, template string, filters ...interface{}) string {
	t.Helper()
	b := bindings()
	tee := product("10", "Tee")
	catalog := map[string]interface{}{}
	if template == "collection" {
		catalog = b["collection"].(map[string]interface{})
	} else {
		b["search"] = catalog
		catalog["performed"], catalog["terms"], catalog["url"] = true, "tee", "/search/"
		catalog["results"], catalog["results_count"] = []interface{}{tee}, 1
	}
	active := false
	for _, f := range filters {
		active = active || f.(map[string]interface{})["active"] == true
	}
	catalog["filters_available"], catalog["filters"], catalog["has_active_filters"], catalog["filters_clear_url"] = true, filters, active, "/collections/shirts/"
	catalog["sort_options"], catalog["sort_by"], catalog["default_sort_by"] = []interface{}{map[string]interface{}{"value": "manual", "name": "Featured"}}, "manual", "manual"
	return renderWith(t, nil, template, b)
}

var inputTag = regexp.MustCompile(`(?s)<input\b[^>]*>`)

// inputs are the controls on the page that submit this name and value (the sort form's hidden copies aside).
func inputs(html, name, value string) []string {
	var out []string
	for _, tag := range inputTag.FindAllString(html, -1) {
		if !strings.Contains(tag, `type="hidden"`) && strings.Contains(tag, `name="`+name+`"`) && (value == "*" || strings.Contains(tag, `value="`+value+`"`)) {
			out = append(out, tag)
		}
	}
	return out
}

// Option names are the merchant's own words in any script. The theme submits the engine's parameter
// names and values as given, and every control keeps an id of its own for its label to point at.
func TestFilterControlsKeepEngineNamesAndUniqueIDs(t *testing.T) {
	for _, template := range []string{"collection", "search"} {
		html := renderFilters(t, template,
			facet("option:颜色", "list", "filter.v.option.颜色", map[string]interface{}{"values": []interface{}{facetValue("红色", "Red", 2, false), facetValue("red, dark", "Red, dark", 1, false)}}),
			facet("option:尺寸", "list", "filter.v.option.尺寸", map[string]interface{}{"values": []interface{}{facetValue("大", "Large", 2, false)}}),
			facet("metafield:product:custom.weight", "number", "filter.p.m.custom.weight", map[string]interface{}{"min": "100", "max": "900"}),
			facet("metafield:product:custom.organic", "boolean", "filter.p.m.custom.organic", map[string]interface{}{"values": []interface{}{facetValue("1", "Yes", 2, false)}}))
		for _, want := range [][2]string{{"filter.v.option.颜色", "红色"}, {"filter.v.option.颜色", "red, dark"}, {"filter.v.option.尺寸", "大"}, {"filter.p.m.custom.weight.gte", "*"}, {"filter.p.m.custom.weight.lte", "*"}, {"filter.p.m.custom.organic", "1"}} {
			if len(inputs(html, want[0], want[1])) == 0 {
				t.Errorf("%s: no control submits %s=%s", template, want[0], want[1])
			}
		}
		seen := map[string]bool{}
		for _, m := range regexp.MustCompile(`<input\b[^>]*\bid="([^"]*)"`).FindAllStringSubmatch(html, -1) {
			if seen[m[1]] {
				t.Errorf("%s: two controls share the id %q", template, m[1])
			}
			seen[m[1]] = true
		}
	}
}

// A boolean filter is one switch for "yes". "No" can only come from a link: it then shows as chosen and
// can be taken back, and it stays in the form, so another change does not drop it.
func TestBooleanFilterIsOneSwitch(t *testing.T) {
	const name = "filter.p.m.custom.organic"
	organic := func(active bool, values ...interface{}) map[string]interface{} {
		return facet("Organic", "boolean", name, map[string]interface{}{"active": active, "values": values})
	}
	for _, tc := range []struct {
		name            string
		filter          map[string]interface{}
		yes, no         bool // whether the page checks "yes", and whether it offers "no" (checked)
		disabled        bool
		chip, removeURL string
	}{
		{"off", organic(false, facetValue("1", "true", 3, false), facetValue("0", "false", 2, false)), false, false, false, "", ""},
		{"yes", organic(true, facetValue("1", "true", 3, true), facetValue("0", "false", 2, false)), true, false, false, "Organic: Yes", "?without=1"},
		{"no, from a link", organic(true, facetValue("1", "true", 3, false), facetValue("0", "false", 2, true)), false, true, false, "Organic: No", "?without=0"},
		{"nothing is yes", organic(false, facetValue("0", "false", 2, false)), false, false, true, "", ""},
	} {
		html := renderFilters(t, "collection", tc.filter)
		yes := inputs(html, name, "1")
		for _, tag := range yes {
			if !strings.Contains(tag, "switch") || strings.Contains(tag, " checked") != tc.yes || strings.Contains(tag, " disabled") != tc.disabled {
				t.Errorf("%s: switch = %s, want checked %v, disabled %v", tc.name, tag, tc.yes, tc.disabled)
			}
		}
		if len(yes) == 0 {
			t.Errorf("%s: the filter has no switch", tc.name)
		}
		if no := inputs(html, name, "0"); (len(no) > 0) != tc.no || (tc.no && !strings.Contains(no[0], " checked")) {
			t.Errorf("%s: \"no\" controls = %v, want shown and checked: %v", tc.name, no, tc.no)
		}
		chips := between(html, `<ul class="chips"`, `</ul>`)
		if (chips != "") != (tc.chip != "") || !strings.Contains(chips, tc.chip) || !strings.Contains(chips, tc.removeURL) {
			t.Errorf("%s: chips = %q, want %q to %q", tc.name, chips, tc.chip, tc.removeURL)
		}
	}
}

// A number range has the price range's fields and slider without a currency. The slider's ends sit on
// whole steps at or outside the facet's bounds, so dragging a thumb to its end means "no limit".
func TestNumberRangeHasNoCurrency(t *testing.T) {
	number := func(min, max string) string {
		html := renderFilters(t, "collection", facet("Weight", "number", "filter.p.m.custom.weight", map[string]interface{}{"min": min, "max": max, "active": true, "selected_min": min}))
		if chips := between(html, `<ul class="chips"`, `</ul>`); !strings.Contains(chips, min+" – Any") || strings.Contains(chips, "USD") {
			t.Errorf("%s–%s: chips = %q", min, max, chips)
		}
		return between(html, `class="facet"`, `</details>`)
	}
	for _, tc := range []struct{ min, max, low, high, step string }{
		{"100", "900", "100", "900", "1"},
		{"27.5", "139.99", "27", "140", "1"},
		{"-40", "5.5", "-40", "6", "1"},
		{"1.25", "9.5", "1.2", "9.5", "0.1"},
		{"0.1", "0.9", "0.1", "0.9", "0.01"},
	} {
		got := number(tc.min, tc.max)
		if !strings.Contains(got, `min="`+tc.low+`" max="`+tc.high+`" step="`+tc.step+`"`) || !strings.Contains(got, `data-min="`+tc.low+`" data-max="`+tc.high+`"`) {
			t.Errorf("%s–%s: slider = %s, want %s–%s by %s", tc.min, tc.max, between(got, "data-price-range", "data-range-max"), tc.low, tc.high, tc.step)
		}
		if strings.Contains(got, "facet-price__prefix") {
			t.Errorf("%s–%s: a number range shows a currency", tc.min, tc.max)
		}
	}
	// One value only: there is nothing to slide between, and the fields stay.
	if got := number("180", "180"); strings.Contains(got, `type="range"`) || len(inputs(got, "filter.p.m.custom.weight.gte", "180")) != 1 {
		t.Errorf("a single value renders %s", got)
	}
	price := renderFilters(t, "collection", facet("Price", "price", "filter.v.price", map[string]interface{}{"is_price": true, "min": "27.00", "max": "139.99"}))
	if !strings.Contains(price, `<span class="facet-price__prefix" aria-hidden="true">$</span>`) {
		t.Error("the price range lost its currency")
	}
	if n := strings.Count(price, `type="range"`); n%2 != 0 || n == 0 {
		t.Error("the price range has " + strconv.Itoa(n) + " sliders")
	}
}

// A configured filter can have nothing to offer in a list: no product there has a brand, or a weight.
// It leaves no empty group; one that arrived by link stays, so that the shopper can undo it.
func TestFilterWithNothingToChooseIsLeftOut(t *testing.T) {
	html := renderFilters(t, "collection",
		facet("brand", "list", "filter.p.brand", nil),
		facet("organic", "boolean", "filter.p.m.custom.organic", nil),
		facet("weight", "number", "filter.p.m.custom.weight", nil),
		facet("length", "number", "filter.p.m.custom.length", map[string]interface{}{"active": true, "selected_min": "3"}),
	)
	for _, name := range []string{"filter.p.brand", "filter.p.m.custom.organic", "filter.p.m.custom.weight.gte"} {
		if got := inputs(html, name, "*"); len(got) > 0 {
			t.Errorf("%s still has controls: %q", name, got)
		}
	}
	for _, label := range []string{">brand<", ">organic<", ">weight<"} {
		if strings.Contains(html, label) {
			t.Errorf("the page shows an empty group %s", label)
		}
	}
	if got := inputs(html, "filter.p.m.custom.length.gte", "3"); len(got) == 0 {
		t.Error("an applied range without bounds lost its field")
	}
}
