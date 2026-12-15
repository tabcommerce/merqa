package shipping

import (
	"errors"
	"slices"
	"testing"
)

// A store that was never connected to any site has its shipping settings whole: the facts the editor shows
// are the store's own rows, its ships-from locations are the stock locations written under the store's native
// origin, every change advances the runtime revision and applies it, and refusals are the errors the routes
// map to their codes.
func TestShippingSettingsAreNative(t *testing.T) {
	h := bareHarness(t)
	h.exec(`INSERT INTO commerce.store_settings ( currency, price_decimals, weight_unit, base_country, base_state, checkout_settings)
		VALUES ( 'EUR', 3, 'lbs', 'DE', 'BY', '{"general":{"sell_to":"specific","sell_countries":"[\"DE\",\"AT\",\"FR\"]"}}')`)
	h.exec(`INSERT INTO store_markets ( markets) VALUES ( $1)`, `[
		{"id":"de","name":"Germany","primary":true,"countries":["DE"],"parent_id":""},
		{"id":"at","name":"Austria","primary":false,"active":true,"countries":["AT"],"parent_id":"","inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"inherit"}},
		{"id":"fr","name":"France","primary":false,"active":true,"countries":["FR"],"parent_id":"","inheritance":{"currency":"custom","catalogs":"inherit","domain_language":"custom","shipping":"custom"}}]`)
	// The products module writes stock locations under the store's native origin. Location 0 holds unassigned
	// stock; a row under another origin (a site's, from before) is not the store's.

	h.exec(`INSERT INTO commerce.stock_locations ( location_id, rank, country_code, active, fulfills_online) VALUES
		( 0, 0, '', true, true), ( 5, 1, 'DE', true, true), ( 6, 2, 'AT', false, false)`)

	h.exec(`UPDATE commerce.stock_locations SET name='Hamburg' WHERE location_id=5`)
	got := h.get()
	if len(got.Locations) == 0 || got.Locations[0].Name != "Hamburg" {
		t.Fatal(got.Locations)
	}
	if got.Version != "0" || got.Pending || len(got.Options) != 0 {
		t.Fatalf("a store that saved nothing: %+v", got)
	}
	if got.Currency != "EUR" || got.Decimals != 3 || got.WeightUnit != "lbs" || got.BaseCountry != "DE" {
		t.Errorf("shop facts: %s %d %s %s", got.Currency, got.Decimals, got.WeightUnit, got.BaseCountry)
	}
	// It ships wherever it sells.
	if !slices.Equal(got.ShippingCountries, []string{"DE", "AT", "FR"}) {
		t.Errorf("shipping countries: %v", got.ShippingCountries)
	}
	if i := slices.IndexFunc(got.Countries, func(c Country) bool { return c.Code == "DE" }); i < 0 || got.Countries[i].Name != "Germany" || got.Countries[i].States == nil {
		t.Errorf("countries lack Germany: %d of %d", i, len(got.Countries))
	}
	if slices.ContainsFunc(got.Countries, func(c Country) bool { return c.Name == "" || len(c.Code) != 2 || c.Code == "DD" || c.Code == "UK" }) {
		t.Errorf("countries hold a retired or unnamed code")
	}
	want := []Market{
		{ID: "de", Name: "Germany", Primary: true, Active: true, Countries: []string{"DE"}, StorefrontID: "de", Shipping: "custom", SourceID: "de"},
		{ID: "at", Name: "Austria", Active: true, Countries: []string{"AT"}, StorefrontID: "de", Shipping: "inherit", SourceID: "de"},
		{ID: "fr", Name: "France", Active: true, Countries: []string{"FR"}, StorefrontID: "fr", Shipping: "custom", SourceID: "fr"},
	}
	if !slices.EqualFunc(got.Markets, want, func(a, b Market) bool {
		return a.ID == b.ID && a.Name == b.Name && a.Primary == b.Primary && a.Active == b.Active && slices.Equal(a.Countries, b.Countries) &&
			a.ParentID == b.ParentID && a.StorefrontID == b.StorefrontID && a.Shipping == b.Shipping && a.SourceID == b.SourceID
	}) {
		t.Errorf("markets: %+v", got.Markets)
	}
	if l := got.Locations; len(l) != 2 || l[0].ID != 5 || l[0].CountryCode != "DE" || !l[0].Active || !l[0].FulfillsOnline || l[0].Name == "" || l[1].ID != 6 || l[1].Active {
		t.Errorf("locations are not the ones of the store's native origin: %+v", got.Locations)
	}
	if got.Pickup.State != PickupNotInstalled || got.Pickup.Carriers == nil || got.Pickup.StateTaxCountries == nil {
		t.Errorf("pickup: %+v", got.Pickup)
	}

	// Create: three decimals are the store's, location 5 is one of its own.
	create := Mutation{Version: "0", Key: key(1), MarketID: "de", Enabled: flag(true), Title: "DHL Paket", FreeOver: "49.995", Rates: []Rate{
		{ID: "base", Type: "flat", Cost: "4.995", TransitTime: &Transit{Minimum: 1, Maximum: 2}},
		{ID: "munich", Type: "flat", Cost: "2.5", Locations: []int64{5}},
	}}
	created := h.change(ActionSaveOption, create)
	if revision, delivered := h.runtime(); created.Version != "1" || created.Pending || revision != 1 || delivered != 1 {
		t.Fatalf("create: %+v revision=%d applied=%d", created, revision, delivered)
	}
	option := created.Options[0]
	if len(created.Options) != 1 || option.ID < 1 || option.MarketID != "de" || option.Title != "DHL Paket" || option.FreeOver != "49.995" || option.Delivery != DeliveryAddress ||
		len(option.Rates) != 2 || !slices.Equal(option.Rates[1].Locations, []int64{5}) {
		t.Fatalf("created option: %+v", created.Options)
	}

	// Update.
	update := create
	update.Version, update.Key, update.ID, update.Title, update.Enabled = "1", key(2), option.ID, "DHL Paket Plus", flag(false)
	updated := h.change(ActionSaveOption, update)
	if revision, delivered := h.runtime(); updated.Version != "2" || updated.Pending || revision != 2 || delivered != 2 ||
		len(updated.Options) != 1 || updated.Options[0].ID != option.ID || updated.Options[0].Title != "DHL Paket Plus" || updated.Options[0].Enabled {
		t.Fatalf("update: %+v revision=%d applied=%d", updated, revision, delivered)
	}

	// Refusals keep their errors, and change nothing.
	for name, tc := range map[string]struct {
		action string
		in     func(Mutation) Mutation
		want   func(error) bool
	}{
		"more decimals than the store's":  {ActionSaveOption, func(m Mutation) Mutation { m.Rates = []Rate{{ID: "base", Type: "flat", Cost: "4.9995"}}; return m }, invalidAt("rates[0].cost")},
		"a blank name":                    {ActionSaveOption, func(m Mutation) Mutation { m.Title = " "; return m }, invalidAt("title")},
		"a location of another origin":    {ActionSaveOption, func(m Mutation) Mutation { m.Rates[1].Locations = []int64{9}; return m }, invalidAt("rates[1].locations[0]")},
		"an inactive location":            {ActionSaveOption, func(m Mutation) Mutation { m.Rates[1].Locations = []int64{6}; return m }, invalidAt("rates[1].locations[0]")},
		"a stale version":                 {ActionSaveOption, func(m Mutation) Mutation { m.Version = "1"; return m }, func(err error) bool { return errors.Is(err, ErrConflict) }},
		"the last key for another change": {ActionSaveOption, func(m Mutation) Mutation { m.Key, m.Title = key(2), "Other"; return m }, func(err error) bool { return errors.Is(err, ErrIdempotency) }},
		"an unknown market":               {ActionSaveOption, func(m Mutation) Mutation { m.MarketID = "mars"; return m }, func(err error) bool { return errors.Is(err, ErrMarketNotFound) }},
		"a market that follows another":   {ActionSaveOption, func(m Mutation) Mutation { m.MarketID = "at"; return m }, refused},
		"an unknown option":               {ActionDeleteOption, func(m Mutation) Mutation { m.ID = 999999999; return m }, func(err error) bool { return errors.Is(err, ErrOptionNotFound) }},
		"a policy for Store default":      {ActionSetPolicy, func(m Mutation) Mutation { m.Mode = "inherit"; return m }, refused},
		"a pickup option without an app": {ActionSaveOption, func(m Mutation) Mutation {
			kind := DeliveryPickupPoint
			m.Delivery, m.Carriers = &kind, []string{"dhl"}
			return m
		}, func(err error) bool {
			var pickup *PickupUnavailableError
			return errors.As(err, &pickup) && pickup.State == PickupNotInstalled
		}},
	} {
		base := Mutation{Version: "2", Key: key(3), MarketID: "de", ID: option.ID, Enabled: flag(true), Title: "DHL Paket", Rates: slices.Clone(create.Rates)}
		if _, err := h.svc.Change(h.ctx, h.actor, tc.action, tc.in(base)); !tc.want(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if revision, delivered := h.runtime(); revision != 2 || delivered != 2 {
		t.Fatalf("a refused change moved the runtime: revision=%d applied=%d", revision, delivered)
	}

	// Delete.
	deleted := h.change(ActionDeleteOption, Mutation{Version: "2", Key: key(4), MarketID: "de", ID: option.ID})
	if revision, delivered := h.runtime(); deleted.Version != "3" || deleted.Pending || len(deleted.Options) != 0 || revision != 3 || delivered != 3 {
		t.Fatalf("delete: %+v revision=%d applied=%d", deleted, revision, delivered)
	}
	var left int
	if err := h.db.QueryRow(h.ctx, `SELECT count(*) FROM shipping_options WHERE true`).Scan(&left); err != nil || left != 0 {
		t.Errorf("options left in Postgres: %d (%v)", left, err)
	}
}

// A store that never saved its settings has the defaults the settings form shows: it sells in USD with two
// decimals, weighs in kg, ships everywhere, and has Store default alone.
func TestShippingOfAStoreWithoutSettings(t *testing.T) {
	h := bareHarness(t)
	got := h.get()
	if got.Version != "0" || got.Pending || got.Currency != "USD" || got.Decimals != 2 || got.WeightUnit != "kg" || got.BaseCountry != "" {
		t.Fatalf("defaults: %+v", got)
	}
	if len(got.ShippingCountries) != len(got.Countries) || len(got.Countries) < 200 || !slices.Contains(got.ShippingCountries, "JP") {
		t.Errorf("a store without a ship-to choice ships everywhere: %d of %d", len(got.ShippingCountries), len(got.Countries))
	}
	if m := got.Markets; len(m) != 1 || m[0].ID != "primary" || !m[0].Primary || !m[0].Active || m[0].Countries == nil || len(m[0].Countries) != 0 || m[0].Shipping != "custom" || m[0].SourceID != "primary" {
		t.Errorf("markets: %+v", got.Markets)
	}
	if got.Locations == nil || len(got.Locations) != 0 || got.Options == nil {
		t.Errorf("lists are never null: %+v %+v", got.Locations, got.Options)
	}
	// The ship-to choice of the general settings.
	for choice, want := range map[string][]string{
		`{"ship_to":"specific","ship_countries":"[\"NL\",\"BE\",\"NL\",\"??\"]"}`:    {"NL", "BE"},
		`{"ship_to":"disabled","ship_countries":"[\"NL\"]"}`:                         {},
		`{"ship_to":"","sell_to":"specific","sell_countries":"[\"SE\"]"}`:            {"SE"},
		`{"ship_to":"all","sell_to":"specific","sell_countries":"[\"SE\"]"}`:         nil,
		`{"sell_to":"all_except","exclude_countries":"[\"JP\"]"}`:                    nil,
		`{"ship_to":"specific","ship_countries":"not a list","sell_countries":"[]"}`: {},
	} {
		h.exec(`INSERT INTO commerce.store_settings ( checkout_settings) VALUES ( jsonb_build_object('general', $1::jsonb))
			ON CONFLICT (singleton) DO UPDATE SET checkout_settings = EXCLUDED.checkout_settings`, choice)
		ships := h.get().ShippingCountries
		switch {
		case want != nil && !slices.Equal(ships, want):
			t.Errorf("%s: ships to %v, want %v", choice, ships, want)
		case want == nil && (len(ships) < 200 || slices.Contains(ships, "JP") != (len(ships) == len(got.Countries))):
			t.Errorf("%s: ships to %d countries", choice, len(ships))
		}
	}
}

// The markets of the snapshot follow the store's document: a market's shipping source is the first active
// market with its own shipping walking up from it, Store default when none is; its storefront the nearest
// storefront market, Store default when none is.
func TestShippingMarketsFollowTheDocument(t *testing.T) {
	const document = `[
		{"id":"us","name":"United States","primary":true,"countries":["US"],"parent_id":""},
		{"id":"eu","name":"Europe","active":true,"countries":["DE","FR","IT"],"parent_id":"","inheritance":{"currency":"custom","catalogs":"inherit","domain_language":"custom","shipping":"custom"}},
		{"id":"dach","name":"DACH","active":false,"countries":["DE"],"parent_id":"eu","inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"custom"}},
		{"id":"bavaria","name":"Bavaria","active":true,"countries":["DE:BY"],"parent_id":"dach","inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"inherit"}},
		{"id":"legacy","name":"Legacy","countries":["JP"],"parent_id":""},
		{"id":"shared","name":"Shared","active":true,"countries":["BR"],"parent_id":"gone","inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"shared"}}]`
	markets, err := shippingMarkets([]byte(document), "US")
	if err != nil {
		t.Fatal(err)
	}
	type view struct{ id, parent, storefront, shipping, source string }
	got := []view{}
	for _, m := range markets {
		got = append(got, view{m.ID, m.ParentID, m.StorefrontID, m.Shipping, m.SourceID})
	}
	want := []view{
		{"us", "", "us", "custom", "us"},
		{"eu", "", "eu", "custom", "eu"},
		// A draft market keeps its policy; its options are not quoted, so it and its children look further up.
		{"dach", "eu", "eu", "custom", "eu"},
		{"bavaria", "dach", "eu", "inherit", "eu"},
		// A market without a stored policy keeps its own currency, catalogs and domain, and follows for shipping.
		{"legacy", "", "legacy", "inherit", "us"},
		// The retired "shared" policy follows; a parent that is gone leads to Store default.
		{"shared", "gone", "us", "inherit", "us"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("markets:\n%+v\nwant:\n%+v", got, want)
	}
	if markets[2].Active || !markets[0].Active || !markets[4].Active {
		t.Errorf("active: %+v", markets)
	}

	for name, raw := range map[string]string{"not a list": `{"id":"us"}`, "a market without an id": `[{"name":"x","primary":true}]`, "two markets of one id": `[{"id":"us","primary":true},{"id":"us"}]`} {
		if _, err := shippingMarkets([]byte(raw), "US"); !errors.Is(err, ErrMarketsDocument) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// No document, or an empty one: Store default alone.
	for _, raw := range []string{"", "null", "[]"} {
		if m, err := shippingMarkets([]byte(raw), "GB"); err != nil || len(m) != 1 || m[0].ID != "gb" || m[0].Name != "United Kingdom" || !slices.Equal(m[0].Countries, []string{"GB"}) {
			t.Errorf("%q: %+v (%v)", raw, m, err)
		}
	}
}

func TestDormantPickupDoesNotEnterAddressOptions(t *testing.T) {
	h := newHarness(t)
	h.exec(`INSERT INTO shipping_options(id, market_id, position, enabled, title, rates, delivery, carriers)
		VALUES (42, 'us', 1, true, 'Parcel shop', '[]', 'pickup_point', '{dhl}')`)
	if options := h.get().Options; len(options) != 0 {
		t.Fatalf("dormant option exposed: %+v", options)
	}
	overwrite := express("0", 1)
	overwrite.ID = 42
	address := DeliveryAddress
	overwrite.Delivery = &address
	if _, err := h.svc.Change(h.ctx, h.actor, ActionSaveOption, overwrite); !errors.Is(err, ErrOptionNotFound) {
		t.Fatalf("changed dormant option: %v", err)
	}
	s := h.change(ActionSaveOption, express("0", 2))
	s = h.change(ActionReorderOptions, Mutation{Version: s.Version, Key: key(3), MarketID: "us", IDs: []int64{s.Options[0].ID}})
	s = h.change(ActionSetPolicy, Mutation{Version: s.Version, Key: key(4), MarketID: "ca", Mode: "custom"})
	if len(s.Options) != 2 || s.Options[0].Delivery != DeliveryAddress || s.Options[1].Delivery != DeliveryAddress {
		t.Fatalf("expected two address options: %+v", s.Options)
	}
	var markets []string
	if err := h.db.QueryRow(h.ctx, `SELECT array_agg(market_id) FROM shipping_options WHERE delivery='pickup_point'`).Scan(&markets); err != nil || !slices.Equal(markets, []string{"us"}) {
		t.Fatalf("pickup options deleted or copied: %v, %v", markets, err)
	}
}
