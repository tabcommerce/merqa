package commerceread

import (
	"strings"
	"testing"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

func TestCheckoutStoreWording(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Exec(`INSERT INTO store_markets(markets) VALUES ($1::jsonb)`, twoMarkets)
	s.Exec(`UPDATE commerce.store_settings SET checkout_settings='{"privacy":{"checkout_notice":"Notice: [privacy_policy]"},"policies":{"privacy_page":"1"}}'`)
	s.Exec(`INSERT INTO commerce.content_entries(id, kind,title,slug,status,body_html) VALUES (1,'page','Privacy','privacy','publish','<p>Privacy</p>')`)
	s.Exec(`INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
 SELECT $1,'checkout',1,'',x.locale,x.field,x.value,repeat('a',64),gen_random_uuid()
 FROM (VALUES ('en_US','checkout.contact','Write us'), ('fr_FR','checkout.contact','Contactez-nous'), ('fr_FR','privacy.checkout_notice','Voir [privacy_policy]')) x(locale,field,value)`, s.ID)
	read := func(mc data.Context, checkout bool) *data.PageData {
		t.Helper()
		p, err := (Reader{DB: db}).Page(t.Context(), s.ID, mc, data.PageDataRequest{Route: data.Route{Kind: "index"}, Checkout: checkout})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := read(data.Context{}, false); p.CheckoutWords != nil {
		t.Fatal("exported to theme")
	}
	if p := read(data.Context{}, true); p.CheckoutWords["checkout.contact"] != "Write us" || !strings.Contains(p.Shop.CheckoutNoticeHTML, "Notice:") {
		t.Fatalf("source checkout %v, %s", p.CheckoutWords, p.Shop.CheckoutNoticeHTML)
	}
	p := read(data.Context{Market: "fr", Locale: "fr_FR"}, true)
	if p.CheckoutWords["checkout.contact"] != "Contactez-nous" || p.SourceCheckoutWords["checkout.contact"] != "Write us" || p.SourceLocale != "en_US" || !strings.Contains(p.Shop.CheckoutNoticeHTML, `Voir <a href="/fr/pages/privacy">Privacy</a>`) {
		t.Fatalf("localized checkout %v, %s", p.CheckoutWords, p.Shop.CheckoutNoticeHTML)
	}

	s.Exec(`UPDATE commerce.content_entries SET status='draft' WHERE slug='privacy'`)
	p = read(data.Context{Market: "fr", Locale: "fr_FR"}, true)
	if p.Shop.CheckoutNoticeHTML != "Voir Politique de confidentialité" {
		t.Errorf("unpublished policy: %q", p.Shop.CheckoutNoticeHTML)
	}
	s.Exec(`UPDATE commerce.store_settings SET checkout_settings='{}'`)
	p = read(data.Context{Market: "fr", Locale: "fr_FR"}, true)
	if p.Shop.CheckoutNoticeHTML != "" {
		t.Errorf("cleared notice kept stale translation: %q", p.Shop.CheckoutNoticeHTML)
	}
}
