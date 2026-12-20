package commerceread

import (
	"encoding/json"
	"slices"
	"strings"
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
	for i := range want {
		want[i].ContentHTML = "<p>Policy</p>"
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
	want = []data.Policy{{Type: "privacy", Title: "Confidentialité", URL: "/fr/pages/confidentialite", ContentHTML: "<p>Policy</p>"}}
	if got := read(data.Context{Market: "fr", Locale: "fr_FR"}); !slices.Equal(got, want) {
		t.Fatalf("localized published policies: %v", got)
	}
}

func TestCheckoutPolicyContent(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Exec(`INSERT INTO store_markets(markets) VALUES ($1::jsonb)`, twoMarkets)
	s.Exec(`INSERT INTO commerce.content_entries(kind,title,slug,status,body_html) VALUES
	 ('page','Contact','contact','publish','<p>Contact us</p>'),
	 ('page','Legal notice','legal','publish','<p>Legal notice</p>'),
	 ('page','Cancellations','cancellation','publish','<p>Cancel online</p>')`)
	s.Exec(`UPDATE commerce.store_settings SET checkout_settings=jsonb_build_object('policies',
		(SELECT jsonb_object_agg(slug || '_page', id::text) FROM commerce.content_entries WHERE kind='page'))`)
	s.Exec(`INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
	SELECT $1,'page',e.id,'','fr_FR',x.field,x.value,repeat('a',64),gen_random_uuid()
	FROM commerce.content_entries e CROSS JOIN (VALUES ('title','Annulation'),('content','<p>Annuler en ligne</p>')) x(field,value)
	WHERE e.slug='cancellation'`, s.ID)
	page, err := (Reader{DB: db}).Page(t.Context(), s.ID, data.Context{Market: "fr", Locale: "fr_FR"}, data.PageDataRequest{Route: data.Route{Kind: "index"}})
	if err != nil {
		t.Fatal(err)
	}
	got := page.Shop.Policies
	if len(got) != 3 || got[0].Type != "contact" || got[1].Type != "legal" || got[2].Type != "cancellation" || got[2].Title != "Annulation" {
		t.Fatalf("policy order and title: %+v", got)
	}
	if got[0].ContentHTML != "<p>Contact us</p>" || got[2].ContentHTML != "<p>Annuler en ligne</p>" {
		t.Fatalf("fallback or localized text: %+v", got)
	}
	raw, err := json.Marshal(got)
	if err != nil || strings.Contains(string(raw), "Annuler en ligne") {
		t.Fatalf("public link projection: %s, %v", raw, err)
	}
}
