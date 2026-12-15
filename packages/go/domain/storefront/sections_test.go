package storefront

import (
	"net/url"
	"reflect"
	"testing"
)

// section-rendering.md: ?section_id=<id> (HTML) or ?sections=a,b (JSON, at
// most 5 distinct ids); both, empty, malformed or too many ids are refused.
func TestParseSectionRequest(t *testing.T) {
	for _, tc := range []struct {
		query  string
		active bool
		json   bool
		ids    []string
		bad    bool
	}{
		{query: "variant=5"},
		{query: "section_id=main&variant=5", active: true, ids: []string{"main"}},
		{query: "sections=main,header", active: true, json: true, ids: []string{"main", "header"}},
		{query: "sections=main,main,header", active: true, json: true, ids: []string{"main", "header"}},
		{query: "sections=a,b,c,d,e,a", active: true, json: true, ids: []string{"a", "b", "c", "d", "e"}},
		{query: "sections=a,b,c,d,e,f", active: true, bad: true},
		{query: "section_id=main&sections=header", active: true, bad: true},
		{query: "section_id=", active: true, bad: true},
		{query: "sections=", active: true, bad: true},
		{query: "sections=main,,header", active: true, bad: true},
		{query: "section_id=../etc", active: true, bad: true},
		{query: "section_id=a&section_id=b", active: true, bad: true},
	} {
		q, _ := url.ParseQuery(tc.query)
		got, err := ParseSectionRequest(q)
		if got.Active != tc.active || (err != nil) != tc.bad {
			t.Errorf("%q: active=%v err=%v", tc.query, got.Active, err)
			continue
		}
		if !tc.bad && tc.active && (got.JSON != tc.json || !reflect.DeepEqual(got.IDs, tc.ids)) {
			t.Errorf("%q: got %+v", tc.query, got)
		}
	}
}

// One policy for the Storefront and the CLI preview: pages that carry a
// shopper's data or are the platform's own never answer a section request.
func TestPrivateSectionKinds(t *testing.T) {
	for _, kind := range []string{"recovery", "order_received", "account", "order_pay", "checkout", "cart"} {
		if !PrivateSectionKind(kind) {
			t.Errorf("%s answers section requests", kind)
		}
	}
	for _, kind := range []string{"index", "product", "collection", "page", "blog", "article", "search", "metaobject"} {
		if PrivateSectionKind(kind) {
			t.Errorf("public %s refuses section requests", kind)
		}
	}
}
