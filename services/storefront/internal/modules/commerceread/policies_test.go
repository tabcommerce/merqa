package commerceread

import (
	"slices"
	"testing"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

func TestStorePolicyLinks(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Exec(`INSERT INTO store_markets(markets) VALUES ($1::jsonb)`, twoMarkets)
	for _, slug := range []string{"privacy", "terms", "returns", "shipping"} {
		s.Exec(`INSERT INTO commerce.content_entries(kind, title, slug, status, body_html)
			VALUES ('page', initcap($1), $1, 'publish', '<p>Policy</p>')`, slug)
	}
	read := func(locale data.Context) []data.Policy {
		t.Helper()
		p, err := (Reader{DB: db}).Page(t.Context(), s.ID, locale, data.PageDataRequest{Route: data.Route{Kind: "index"}})
		if err != nil {
			t.Fatal(err)
		}
		return p.Shop.Policies
	}
	us := data.Context{Market: "us", Locale: "en_US"}
	if got := read(us); len(got) != 0 {
		t.Fatalf("unassigned pages: %v", got)
	}
	s.Exec(`UPDATE commerce.store_settings SET checkout_settings = jsonb_build_object('policies',
		(SELECT jsonb_object_agg(slug || '_page', id::text) FROM commerce.content_entries WHERE kind='page'))`)
	want := []data.Policy{
		{Type: "returns", Title: "Returns", URL: "/pages/returns"},
		{Type: "shipping", Title: "Shipping", URL: "/pages/shipping"},
		{Type: "privacy", Title: "Privacy", URL: "/pages/privacy"},
		{Type: "terms", Title: "Terms", URL: "/pages/terms"},
	}
	if got := read(us); !slices.Equal(got, want) {
		t.Fatalf("published policies: %v", got)
	}
	s.Exec(`UPDATE commerce.content_entries SET status='draft' WHERE slug='returns'`)
	s.Exec(`DELETE FROM commerce.content_entries WHERE slug='terms'`)
	s.Exec(`UPDATE commerce.store_settings SET checkout_settings=jsonb_set(checkout_settings,'{policies,shipping_page}','"invalid"')`)
	s.Exec(`INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
	SELECT $1,'page',e.id,'','fr_FR',x.field,x.value,repeat('a',64),gen_random_uuid()
	FROM commerce.content_entries e CROSS JOIN (VALUES ('slug','confidentialite'),('title','Confidentialité')) x(field,value)
	WHERE e.slug='privacy'`, s.ID)
	want = []data.Policy{{Type: "privacy", Title: "Confidentialité", URL: "/fr/pages/confidentialite"}}
	if got := read(data.Context{Market: "fr", Locale: "fr_FR"}); !slices.Equal(got, want) {
		t.Fatalf("localized published policies: %v", got)
	}
}
