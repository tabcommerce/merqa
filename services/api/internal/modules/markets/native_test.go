package markets

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/domain/storefront/data"
)

// The markets module is the platform's own: a store with no Woo connection (the table holds no row for it,
// and the service has no client to call one) saves a markets document checked by the module's own rules,
// reads it back described, advances the runtime revision and has its storefront directory derived from
// the document. A list the rules refuse is answered as it always was: 400 merqa_bad_request and the rule's
// message, with nothing stored.
func TestMarketsReadAndWriteNativeTables(t *testing.T) {
	h := newHarness(t)
	h.svc.deps.Policy = full{}
	connections := func() (n int) {
		t.Helper()
		if err := h.db.QueryRow(h.ctx, `SELECT (to_regclass('woo_connections') IS NOT NULL)::int`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if connections() != 0 {
		t.Fatal("the store must have no Woo connection")
	}

	// The first read stores the default markets from the store's own settings.
	first, err := h.svc.Get(h.ctx, h.store)
	if err != nil || first.Version != "1" || len(first.Markets) != 2 || first.Markets[0].ID != "us" || !first.Markets[0].Primary || first.ShopCurrency != "USD" {
		t.Fatalf("first read: %+v %v", first, err)
	}

	// Each database has its own discount scoped to the delivery market.
	h.exec(`INSERT INTO commerce.discounts(title,method,status,market_ids,starts_at,definition) VALUES ('Benelux launch','automatic','active','{be}',now(),'{"version":1,"action":{"kind":"free_shipping"}}')`)
	newHarness(t).exec(`INSERT INTO commerce.discounts(title,method,status,market_ids,starts_at,definition) VALUES ('Imported','automatic','active','{be}',now(),'{"version":1,"action":{"kind":"free_shipping"}}')`)

	france := MarketInput{ID: "fr", Name: "France", Countries: []string{"FR"}, Languages: []string{"fr_FR", "en_US"},
		Inheritance: &MarketInheritance{Currency: "custom", Catalogs: "inherit", DomainLanguage: "custom", Shipping: "inherit"},
		Currency:    ptr("EUR"), CurrencyDecimals: ptr(2), Rate: ptr("0.92"), Rounding: ptr("x99"), PriceAdjustmentPercent: ptr(2.5), WithdrawalEnabled: ptr(false)}
	belgium := MarketInput{ID: "be", Name: "Belgium", Countries: []string{"BE"}}
	saved, err := h.save("1", us(), france, belgium)
	if err != nil {
		t.Fatal(err)
	}

	// The document is the store's row in store_markets, one version on, holding the rows the rules answered.
	doc := h.document()
	if doc.version != 2 || doc.ids() != "us,fr,be" || len(doc.fx) != 0 {
		t.Fatalf("stored document: %d %s %v", doc.version, doc.ids(), doc.fx)
	}
	var stored []struct {
		ID                string            `json:"id"`
		ParentID          *string           `json:"parent_id"`
		Active            *bool             `json:"active"`
		Currency          string            `json:"currency"`
		Rate              string            `json:"rate"`
		RateMode          string            `json:"rate_mode"`
		Rounding          string            `json:"rounding"`
		Adjustment        float64           `json:"price_adjustment_percent"`
		Languages         []string          `json:"languages"`
		Inheritance       MarketInheritance `json:"inheritance"`
		WithdrawalSource  string            `json:"withdrawal_source"`
		WithdrawalEnabled *bool             `json:"withdrawal_enabled"`
	}
	raw, _ := json.Marshal(doc.rows)
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if fr := stored[1]; fr.Currency != "EUR" || fr.Rate != "0.92" || fr.RateMode != "manual" || fr.Rounding != "x99" || fr.Adjustment != 2.5 || !slices.Equal(fr.Languages, []string{"fr_FR", "en_US"}) ||
		fr.Active == nil || !*fr.Active || fr.ParentID == nil || fr.Inheritance != (MarketInheritance{Currency: "custom", Catalogs: "inherit", DomainLanguage: "custom", Shipping: "inherit"}) {
		t.Errorf("the stored storefront market: %s", raw)
	}
	// What the Storefront's directory reads of a withdrawal choice is the pair, so the pair is stored.
	if fr := stored[1]; fr.WithdrawalSource != "custom" || fr.WithdrawalEnabled == nil || *fr.WithdrawalEnabled || stored[0].WithdrawalSource != "" || stored[0].WithdrawalEnabled != nil {
		t.Errorf("the stored withdrawal choice: %s", raw)
	}
	// A market created without paid settings takes Store default's money and language.
	if be := stored[2]; be.Currency != "USD" || be.Rate != "1" || !slices.Equal(be.Languages, []string{"en_US"}) || be.Inheritance != shippingOnly {
		t.Errorf("the stored delivery market: %s", raw)
	}

	// Read back: the rows with the values in effect and what a read derives.
	read, err := h.svc.Get(h.ctx, h.store)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(read, saved) || read.Version != "2" || read.Pending || len(read.Markets) != 3 {
		t.Fatalf("read back: %+v\nsave answered: %+v", read, saved)
	}
	if taxes := read.Markets[1].Commerce.Taxes; taxes == nil || taxes.Values["display_cart"] != "incl" || taxes.Values["display_shop"] != "incl" {
		t.Fatal("missing EU market defaults", taxes)
	}
	if fr := read.Markets[1]; fr.ID != "fr" || fr.Storefront == nil || !*fr.Storefront || fr.StorefrontID != "fr" || fr.Currency != "EUR" || fr.WithdrawalEnabled || fr.WithdrawalSource != "custom" ||
		!fr.EffectiveLowestPriorPrice || fr.EffectiveConsentMode != "required" {
		t.Errorf("France as read: %+v", fr)
	}
	if be := read.Markets[2]; be.ID != "be" || be.Storefront == nil || *be.Storefront || be.StorefrontID != "us" || be.Currency != "USD" || be.WithdrawalSource != "inherit" {
		t.Errorf("Belgium as read: %+v", be)
	}
	// Belgium is delivered from Store default's storefront, which therefore serves an EEA destination;
	// before the save it served the United States alone.
	if us := read.Markets[0]; !us.WithdrawalEnabled || !us.EffectiveLowestPriorPrice || us.EffectiveConsentMode != "required" || us.WithdrawalSource != "inherit" {
		t.Errorf("Store default as read: %+v", us)
	}
	if us := first.Markets[0]; us.WithdrawalEnabled || us.EffectiveLowestPriorPrice || us.EffectiveConsentMode != "legacy" {
		t.Errorf("Store default before the save: %+v", us)
	}
	if len(read.InertScopes) != 1 || read.InertScopes[0].MarketID != "be" || read.InertScopes[0].Kind != "discount" || read.InertScopes[0].Name != "Benelux launch" || read.InertScopes[0].ID < 1 {
		t.Errorf("inert scopes: %+v", read.InertScopes)
	}

	// The runtime revision advanced with the first document and with the save, and each was applied: the
	// storefront directory is derived from the document, as the Storefront derives it.
	if revision, delivered := h.applied(); revision != 2 || delivered != 2 {
		t.Fatalf("runtime: revision %d applied %d", revision, delivered)
	}
	dir, err := h.runtime.Directory(h.ctx, h.store)
	if err != nil || len(dir.Markets) != 2 || dir.Markets[0].ID != "us" || dir.Markets[1].ID != "fr" {
		t.Fatalf("directory: %+v %v", dir, err)
	}
	if fr := dir.Markets[1]; fr.Currency != "EUR" || !reflect.DeepEqual(fr.Paths, []data.MarketPath{{Locale: "fr_FR", Prefix: "/fr"}, {Locale: "en_US", Prefix: "/fr/en"}}) ||
		fr.WithdrawalEnabled == nil || *fr.WithdrawalEnabled {
		t.Errorf("the directory's France: %+v", fr)
	}

	// The rules refuse an invalid document as they always did, and nothing is stored or applied.
	for name, tc := range map[string]struct {
		markets []MarketInput
		want    string
	}{
		"two markets for one place": {[]MarketInput{us(), france, belgium, {ID: "belgique", Name: "Belgique", Countries: []string{"BE"}}}, "Two markets cannot include exactly the same countries and regions."},
		"storefronts that overlap": {[]MarketInput{us(), france, {ID: "be", Name: "Benelux and France", Countries: []string{"BE", "FR", "NL"}, Inheritance: &MarketInheritance{Currency: "custom", Catalogs: "inherit", DomainLanguage: "inherit", Shipping: "inherit"}}, {ID: "west", Name: "West", Countries: []string{"FR", "ES"}}},
			"Only markets that customize just shipping can share countries or regions; a market with its own currency, catalog, domain or settings must be separate from, or nested in, the others."},
		"an unknown country":      {[]MarketInput{us(), france, {ID: "be", Name: "Belgium", Countries: []string{"B3"}}}, `Market 3: unknown country "B3".`},
		"a country listed twice":  {[]MarketInput{us(), france, {ID: "be", Name: "Belgium", Countries: []string{"BE", "BE"}}}, "Choose each country once."},
		"a state of a storefront": {[]MarketInput{us(), {ID: "fr", Name: "France", Countries: []string{"FR", "US:CA"}}, belgium}, "A market with states or provinces can customize only shipping."},
		"no Store default":        {[]MarketInput{france, belgium}, "Exactly one market is primary."},
		"no markets":              {nil, "Between 1 and 50 markets."},
		"a reserved path":         {[]MarketInput{us(), france, {ID: "checkout", Name: "Belgium", Countries: []string{"BE"}}}, "checkout is already a storefront path; choose another market id or language."},
	} {
		_, err := h.save("2", tc.markets...)
		var refused *adminerr.Error
		if !errors.As(err, &refused) || refused.Status != 400 || refused.Code != "merqa_bad_request" || refused.Message != tc.want {
			t.Errorf("%s: %v", name, err)
		}
		if revision, delivered := h.applied(); h.document().version != 2 || h.document().ids() != "us,fr,be" || revision != 2 || delivered != 2 {
			t.Fatalf("%s: a refused list changed the store: version %d revision %d", name, h.document().version, revision)
		}
	}
	// A save made on a version the document left is a conflict.
	if _, err := h.save("1", us()); !errors.Is(err, ErrConflict) {
		t.Errorf("a stale save: %v", err)
	}

	// What a market's shoppers need before they can buy is read from the store's own rows too.
	check := func(r Readiness, market, code string) ReadinessCheck {
		t.Helper()
		for _, m := range r.Markets {
			if m.MarketID != market {
				continue
			}
			for _, c := range m.Checks {
				if c.Code == code {
					return c
				}
			}
		}
		t.Fatalf("no %s check for %s: %+v", code, market, r)
		return ReadinessCheck{}
	}
	h.exec(`INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed,checkout_selection,checkout_publishable_key) VALUES('stripe','test',1,encode(sha256(convert_to('native:' || (SELECT store_id::text FROM store_identity),'UTF8')),'hex'),'acct_fixture','fixture','selected','pk_test_fixture')`)
	ready, err := h.svc.Readiness(h.ctx, h.store)
	if err != nil || !ready.InventoryKnown || len(ready.Markets) != 2 {
		t.Fatalf("readiness: %+v %v", ready, err)
	}
	if ship := check(ready, "fr", "shipping_options"); ship.State != "blocking" || !slices.Equal(ship.Countries, []string{"FR"}) || !slices.Equal(ship.SourceMarketIDs, []string{"us"}) {
		t.Errorf("shipping without options: %+v", ship)
	}
	if tax := check(ready, "fr", "tax_rates"); tax.State != "warning" || !slices.Equal(tax.Countries, []string{"FR"}) {
		t.Errorf("taxes without rates: %+v", tax)
	}
	if rate, payment := check(ready, "fr", "currency_rate"), check(ready, "fr", "payment_currency"); rate.State != "ok" || payment.State != "ok" {
		t.Errorf("rate %+v payment %+v", rate, payment)
	}
	h.exec(`UPDATE commerce.payment_grants SET mode='live', checkout_publishable_key='pk_live_fixture' WHERE provider='stripe'`)
	live, err := h.svc.Readiness(h.ctx, h.store)
	if err != nil || check(live, "fr", "payment_currency").State != "ok" {
		t.Fatalf("live EUR readiness: %+v %v", live, err)
	}
	settings, err := h.svc.Get(h.ctx, h.store)
	if err != nil || !slices.ContainsFunc(settings.Gateways, func(g GatewayCurrencies) bool { return g.ID == "stripe" && slices.Contains(g.Currencies, "EUR") }) {
		t.Fatalf("missing Stripe currency list: %+v %v", settings.Gateways, err)
	}
	// France follows Store default's shipping: an option there serves both.
	h.exec(`INSERT INTO shipping_options ( market_id, position, enabled, title, rates) VALUES ( 'us', 1, true, 'Standard', '[{"type":"flat","amount":"5"}]')`)
	ready, err = h.svc.Readiness(h.ctx, h.store)
	if err != nil {
		t.Fatal(err)
	}
	for _, market := range []string{"us", "fr"} {
		if ship := check(ready, market, "shipping_options"); ship.State != "ok" || len(ship.Countries) != 0 {
			t.Errorf("%s shipping with an option: %+v", market, ship)
		}
	}

	if connections() != 0 {
		t.Error("the module created a Woo connection")
	}
}

// The provenance of an automatic rate is read as stored while it still describes the shop's currency and
// the market's; a current rate older than a week is stale, and a market with none is pending.
func TestAutomaticRateStatus(t *testing.T) {
	sh := shop{Currency: "USD", Decimals: 2, Country: "US", Locale: "en_US"}
	rows, problem := decodeRows(json.RawMessage(`[
	 {"id":"us","name":"United States","primary":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","price_adjustment_percent":0,"rounding":"none","languages":["en_US"]},
	 {"id":"eu","name":"Europe","primary":false,"countries":["FR"],"currency":"EUR","currency_decimals":2,"rate":"0.92","rate_mode":"automatic","price_adjustment_percent":0,"rounding":"none","languages":["fr_FR"]},
	 {"id":"uk","name":"United Kingdom","primary":false,"countries":["GB"],"currency":"GBP","currency_decimals":2,"rate":"0.8","rate_mode":"automatic","price_adjustment_percent":0,"rounding":"none","languages":["en_GB"]},
	 {"id":"jp","name":"Japan","primary":false,"countries":["JP"],"currency":"JPY","currency_decimals":0,"rate":"150","rate_mode":"automatic","price_adjustment_percent":0,"rounding":"none","languages":["ja"]},
	 {"id":"ca","name":"Canada","primary":false,"countries":["CA"],"currency":"CAD","currency_decimals":2,"rate":"1.4","rate_mode":"manual","price_adjustment_percent":0,"rounding":"none","languages":["en_US"]}]`))
	if problem != "" {
		t.Fatal(problem)
	}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	fx := json.RawMessage(`{"eu":{"base":"USD","currency":"EUR","status":"current","date":"2026-12-09","provider":"frankfurter"},
	 "uk":{"base":"USD","currency":"GBP","status":"current","date":"2026-11-25"},
	 "jp":{"base":"EUR","currency":"JPY","status":"current","date":"2026-12-09"},
	 "ca":{"status":"failed"}}`)
	got := sh.describe(rows, fx, now).FX
	want := map[string]FXState{"eu": {Status: "current", Provider: "frankfurter", Date: "2026-12-09"}, "uk": {Status: "stale", Date: "2026-11-25"}, "jp": {Status: "pending"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rate status: %+v", got)
	}
}
