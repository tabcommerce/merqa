package markets

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
)

type ReadinessCheck struct {
	Code, State                         string
	Countries, SourceMarketIDs, Locales []string
	ThemeID, Domain                     string
}

type MarketReadiness struct {
	MarketID, Name string
	Checks         []ReadinessCheck
}

type Readiness struct {
	InventoryKnown bool
	Markets        []MarketReadiness
}

// liveMarket is what a storefront market's shoppers need before they can buy, read from the store's own
// rows: its shipping options, tax rates and rate. A nil list is a fact that is not known.
type liveMarket struct {
	ID                  string
	Name                string
	Languages           []string
	Domain              *string
	Shipping            string
	Countries           []string
	Sources             []string
	MissingTaxCountries []string
	Payment             string
	Rate                string
}

// readinessOption is what readiness reads of a shipping option.
type readinessOption struct {
	MarketID string `json:"market_id"`
	Enabled  bool   `json:"enabled"`
	Rates    []struct {
		Type        string  `json:"type"`
		Collections []int64 `json:"collections"`
		Locations   []int64 `json:"locations"`
	} `json:"rates"`
}

func directoryReadiness(dir *data.MarketDirectory, market data.Market) ReadinessCheck {
	check := ReadinessCheck{Code: "storefront_route", State: "unknown", Domain: market.Domain}
	if dir == nil || len(market.Languages) == 0 {
		return check
	}
	check.State = "ok"
	for _, locale := range market.Languages {
		selected, found := storefront.Find(dir, market.ID, locale)
		resolved, _, _ := storefront.Resolve(dir, selected.Prefix+"/")
		if !found || resolved.Market.ID != market.ID || resolved.Locale != locale {
			check.State = "blocking"
			check.Locales = append(check.Locales, locale)
		} else if check.State == "ok" && selected.Market.Domain != market.Domain {
			check.State = "warning"
		}
	}
	return check
}

func translationsCheck(source string, locales []string, theme uuid.UUID, states map[string]string) ReadinessCheck {
	c := ReadinessCheck{Code: "theme_translations", State: "unknown"}
	if theme != uuid.Nil {
		c.ThemeID = theme.String()
	}
	if source == "" || len(locales) == 0 {
		return c
	}
	c.State = "ok"
	for _, locale := range locales {
		if locale == source || states[locale] == "ok" {
			continue
		}
		c.Locales = append(c.Locales, locale)
		if states[locale] != "warning" {
			c.State = "unknown"
		} else if c.State == "ok" {
			c.State = "warning"
		}
	}
	return c
}

func liveCheck(code, state string, known ...string) ReadinessCheck {
	if !slices.Contains(known, state) {
		state = "unknown"
	}
	return ReadinessCheck{Code: code, State: state}
}

// shippingReadiness answers whether the countries a storefront sells to can be shipped to: the countries
// with no enabled option of any of their shipping sources, and the sources whose options depend on the cart
// (no unconditional flat rate), for the shipping editor. A country some market names through its states is
// checked state by state.
func shippingReadiness(rows []row, countries []string, byState map[string]bool, options []readinessOption) (state string, missing, fix []string) {
	missing, fix = []string{}, []string{}
	warning := false
	for _, country := range countries {
		regions := []string{""}
		if byState[country] {
			regions = states(country)
		}
		offered := false
		for _, region := range regions {
			sources := shippingSources(rows, country, region)
			unconditional := false
			for _, option := range options {
				if !option.Enabled || !slices.Contains(sources, option.MarketID) {
					continue
				}
				offered = true
				for _, rate := range option.Rates {
					if rate.Type == "flat" && len(rate.Collections) == 0 && len(rate.Locations) == 0 {
						unconditional = true
					}
				}
				if unconditional {
					break
				}
			}
			if !unconditional {
				warning = true
				for _, source := range sources {
					if !slices.Contains(fix, source) {
						fix = append(fix, source)
					}
				}
			}
		}
		if !offered {
			missing = append(missing, country)
		}
	}
	switch {
	case len(missing) == len(countries):
		state = "blocking"
	case warning:
		state = "warning"
	default:
		state = "ok"
	}
	return state, missing, fix
}

// live derives every storefront market's buying prerequisites from the store's own rows: its document,
// its shipping options and the countries its tax rates name ("" is a rate for every country).
func (s shop) live(stored []row, options []readinessOption, taxCountries []string) []liveMarket {
	rows := resolve(s.withShopMoney(stored))
	b := newBook(rows)
	byState := map[string]bool{}
	for _, m := range rows {
		if !m.Active {
			continue
		}
		for _, member := range m.Countries {
			if country, state := region(member); state != "" {
				byState[country] = true
			}
		}
	}
	out := []liveMarket{}
	gateways := s.gateways()
	for _, m := range rows {
		if !m.Active || !m.storefront() {
			continue
		}
		countries, domain := b.coveredBy(m.ID), m.Domain
		payment := "blocking"
		for _, g := range gateways {
			decimals, supported := g.Decimals[m.Currency]
			if g.Status == "any" || (supported && m.CurrencyDecimals == decimals) {
				payment = "ok"
				break
			}
		}
		live := liveMarket{ID: m.ID, Name: m.Name, Languages: m.Languages, Domain: &domain, MissingTaxCountries: []string{}, Payment: payment, Rate: "unknown"}
		live.Shipping, live.Countries, live.Sources = shippingReadiness(rows, countries, byState, options)
		if !slices.Contains(taxCountries, "") {
			for _, country := range countries {
				if !slices.Contains(taxCountries, country) {
					live.MissingTaxCountries = append(live.MissingTaxCountries, country)
				}
			}
		}
		if rate, err := strconv.ParseFloat(m.Rate, 64); m.RateMode == "manual" && err == nil && rate > 0 {
			live.Rate = "ok"
		}
		out = append(out, live)
	}
	return out
}

// Readiness takes one read-only snapshot of the store (including unseeded stores) and derives every
// storefront market's checks from it, whatever the number of markets.
func (s *Service) Readiness(ctx context.Context, store uuid.UUID) (Readiness, error) {
	var (
		input sqlc.GetMarketReadinessInputsRow
		facts sqlc.MarketReadinessFactsRow
		sh    shop
	)
	err := pgx.BeginTxFunc(ctx, s.deps.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) (err error) {
		q := sqlc.New(tx)
		if input, err = q.GetMarketReadinessInputs(ctx); err != nil {
			return err
		}
		if facts, err = q.MarketReadinessFacts(ctx); err != nil {
			return err
		}
		sh, err = readShop(ctx, q)
		return err
	})
	if err != nil {
		return Readiness{}, err
	}
	var saved []Market
	if len(input.Markets) > 0 {
		if err = json.Unmarshal(input.Markets, &saved); err != nil {
			return Readiness{}, err
		}
	}
	var dir *data.MarketDirectory
	if len(input.Directory) > 0 {
		if err = json.Unmarshal(input.Directory, &dir); err != nil {
			return Readiness{}, err
		}
	}
	var options []readinessOption
	if err = json.Unmarshal(facts.Options, &options); err != nil {
		return Readiness{}, err
	}

	// A document the rules cannot read leaves every live fact unknown.
	var live map[string]liveMarket
	var listed []liveMarket
	sourceLocale := ""
	if rows, err := sh.stored(input.Markets); err == nil {
		listed, sourceLocale = sh.live(rows, options, facts.TaxCountries), sh.Locale
		live = make(map[string]liveMarket, len(listed))
		for _, m := range listed {
			live[m.ID] = m
		}
	}

	out := Readiness{InventoryKnown: saved != nil || live != nil, Markets: []MarketReadiness{}}
	if saved == nil {
		// Before the first Markets editor read the store has no document: its Store default is the one
		// its settings describe, or the one in its last derived directory.
		if live != nil {
			for _, m := range listed {
				saved = append(saved, Market{ID: m.ID, Name: m.Name, Primary: true})
			}
		} else if dir != nil {
			for _, m := range dir.Markets {
				saved = append(saved, Market{ID: m.ID, Name: m.Name})
			}
			out.InventoryKnown = input.DirectoryRevision == input.Revision && len(saved) > 0
		}
	}

	targets := []string{}
	for _, m := range listed {
		for _, l := range m.Languages {
			if l != sourceLocale && !slices.Contains(targets, l) {
				targets = append(targets, l)
			}
		}
	}
	var translations map[string]string
	if len(targets) > 0 && sourceLocale != "" && input.ThemeID != uuid.Nil && s.deps.TranslationReadiness != nil {
		translations, err = s.deps.TranslationReadiness(ctx, store, input.ThemeID, targets)
		if err != nil {
			translations = nil
		}
	}
	if ctx.Err() != nil {
		return Readiness{}, ctx.Err()
	}
	if input.DirectoryRevision != input.Revision {
		dir = nil
	}
	expectedMarkets := make(map[string]data.Market)
	served := dir
	if dir != nil {
		for _, entry := range dir.Markets {
			expectedMarkets[entry.ID] = entry
		}
		served = storefront.WithVerifiedMarketDomains(dir, input.CustomHosts)
		if s.deps.PrimaryOnly {
			served = storefront.PrimaryOnly(served)
		}
	}
	for _, m := range saved {
		if !IsStorefront(m) {
			continue
		}
		f := live[m.ID]
		ship := liveCheck("shipping_options", f.Shipping, "ok", "warning", "blocking")
		if f.Countries == nil || f.Sources == nil {
			ship.State = "unknown"
		} else {
			ship.Countries, ship.SourceMarketIDs = f.Countries, f.Sources
		}
		tax := ReadinessCheck{Code: "tax_rates", State: "unknown", Countries: f.MissingTaxCountries}
		if f.MissingTaxCountries != nil {
			tax.State = "ok"
			if len(f.MissingTaxCountries) > 0 {
				tax.State = "warning"
			}
		}
		expected := expectedMarkets[m.ID]
		expected.ID = m.ID
		if f.ID != "" {
			expected.Languages = f.Languages
			if f.Domain != nil {
				expected.Domain = *f.Domain
			}
		}
		route := directoryReadiness(served, expected)
		if f.ID != "" && f.Domain == nil {
			route.State = "unknown"
		}
		if served != nil && !input.HasHost {
			route.State = "blocking"
		}
		out.Markets = append(out.Markets, MarketReadiness{MarketID: m.ID, Name: m.Name, Checks: []ReadinessCheck{
			ship, tax, liveCheck("payment_currency", f.Payment, "ok", "warning", "blocking"),
			liveCheck("currency_rate", f.Rate, "ok", "warning"),
			translationsCheck(sourceLocale, f.Languages, input.ThemeID, translations), route,
		}})
	}
	return out, nil
}
