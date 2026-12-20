package pages

import (
	"testing"

	"tabcommerce.io/themeproto"
)

// Fetching a policy sees the same current language and publications as
// checkout, without a theme render, order lookup or payment form.
func TestCheckoutPolicyReadsPublishedMarketPagesOnly(t *testing.T) {
	s := newShopPages(t)
	s.ctx = t.Context()
	s.theme = themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: map[string][]byte{"templates/checkout.liquid": []byte("custom checkout")}}
	s.Exec(`INSERT INTO commerce.content_entries(kind, title, slug, status, body_html)
VALUES ('page','Terms','terms','publish','Original'),('page','About','unassigned','publish','Unrelated')`)
	s.Exec(`UPDATE commerce.store_settings SET checkout_settings=jsonb_build_object('policies',
 (SELECT jsonb_object_agg(slug || '_page', id::text) FROM commerce.content_entries WHERE slug='terms'))`)
	s.Exec(`INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
 SELECT $1,'page',id,'','fr_FR','content','Traduit',repeat('a',64),gen_random_uuid() FROM commerce.content_entries WHERE slug='terms'`, s.ID)
	const path = "/fr/checkout?checkout_policy=version"
	page := s.page(t, path)
	co := page.Checkout
	if !page.Private || co == nil || co.Form != nil || co.Takeover != nil || co.LocaleCode != "fr_FR" || co.Prefix != "/fr" || len(co.Policies) != 1 || co.Policies[0].ContentHTML != "Traduit" {
		t.Fatal("policy request did not select the French published page alone")
	}
	s.Exec(`UPDATE commerce.content_entries SET status='draft' WHERE slug='terms'`)
	if gone := s.page(t, path).Checkout; gone == nil || len(gone.Policies) != 0 {
		t.Fatal("unpublished page still readable")
	}
}
