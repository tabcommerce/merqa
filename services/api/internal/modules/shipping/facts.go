package shipping

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/text/language"
	"golang.org/x/text/language/display"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// facts is what the options refer to, read from the store's own rows: its money, units and address
// (commerce.store_settings), its markets (store_markets.markets), its stock locations
// (commerce.stock_locations) and where it ships and taxes by state.
type facts struct {
	Currency          string
	Decimals          int
	WeightUnit        string
	Countries         []Country
	BaseCountry       string
	ShippingCountries []string
	Markets           []Market
	Locations         []Location
	// PickupStateTax lists the countries where tax by state stops pickup points (pickup-points.md "Tax"), sorted.
	PickupStateTax []string
	// PickupStateTaxAnywhere: a tax rate with a state and no country is the reason.
	PickupStateTaxAnywhere bool
}

func (f facts) market(id string) (Market, bool) {
	i := slices.IndexFunc(f.Markets, func(m Market) bool { return m.ID == id })
	if i < 0 {
		return Market{}, false
	}
	return f.Markets[i], true
}

// ErrMarketsDocument: the store's markets document cannot be read as markets.
var ErrMarketsDocument = errors.New("shipping: the store's markets document is invalid")

// knownCountries are the countries the engine knows, by English name: every current ISO 3166 country of
// the language data. No table of states or provinces exists, so a country lists none.
var knownCountries = func() []Country {
	names := display.English.Regions()
	out := []Country{}
	for _, region := range language.Supported.Regions() {
		code := region.String()
		// Retired codes (DD, SU, UK) canonicalize to their successor or have no name.
		if !region.IsCountry() || len(code) != 2 || region.Canonicalize() != region || names.Name(region) == "" {
			continue
		}
		out = append(out, Country{Code: code, Name: names.Name(region), States: []State{}})
	}
	slices.SortFunc(out, func(a, b Country) int { return strings.Compare(a.Name, b.Name) })
	return out
}()

func knownCountry(code string) (Country, bool) {
	i := slices.IndexFunc(knownCountries, func(c Country) bool { return c.Code == code })
	if i < 0 {
		return Country{}, false
	}
	return knownCountries[i], true
}

// facts reads the store's shipping facts. st holds the market rows of the revision the options were read
// at, so markets and options are of one revision.
func (s *Service) facts(ctx context.Context, store uuid.UUID, st state) (facts, error) {
	q := sqlc.New(s.deps.DB)
	shop, err := q.NativeShopFacts(ctx)
	if err != nil {
		return facts{}, err
	}
	destinations, err := q.GetShippingDestinations(ctx)
	if err != nil {
		return facts{}, err
	}
	locations, err := q.ShippingLocations(ctx)
	if err != nil {
		return facts{}, err
	}
	out := facts{Currency: shop.Currency, Decimals: int(shop.PriceDecimals), WeightUnit: shop.WeightUnit, BaseCountry: shop.BaseCountry,
		Countries: knownCountries, ShippingCountries: shipTo(destinations), Locations: make([]Location, 0, len(locations))}
	if out.Markets, err = shippingMarkets(st.marketRows, shop.BaseCountry); err != nil {
		return facts{}, err
	}
	for _, l := range locations {
		out.Locations = append(out.Locations, Location{ID: l.LocationID, Name: l.Name, CountryCode: l.CountryCode, Active: l.Active, FulfillsOnline: l.FulfillsOnline, PickupEnabled: l.PickupEnabled})
	}
	out.PickupStateTax, out.PickupStateTaxAnywhere = pickupStateTax(destinations.StateTaxCountries, out.ShippingCountries)
	return out, nil
}

// shipTo is where the store ships, from its general settings: everywhere, the countries it names, nowhere
// when shipping is switched off, or (no choice made) wherever it sells.
func shipTo(d sqlc.GetShippingDestinationsRow) []string {
	all := make([]string, 0, len(knownCountries))
	for _, c := range knownCountries {
		all = append(all, c.Code)
	}
	// listed is a stored country list: the known countries of a JSON array, each once.
	listed := func(raw string) []string {
		var codes []string
		_ = json.Unmarshal([]byte(raw), &codes)
		out := []string{}
		for _, code := range codes {
			if _, ok := knownCountry(code); ok && !slices.Contains(out, code) {
				out = append(out, code)
			}
		}
		return out
	}
	switch d.ShipTo {
	case "all":
		return all
	case "specific":
		return listed(d.ShipCountries)
	case "disabled":
		return []string{}
	}
	switch d.SellTo {
	case "specific":
		return listed(d.SellCountries)
	case "all_except":
		excluded := listed(d.ExcludeCountries)
		return slices.DeleteFunc(all, func(code string) bool { return slices.Contains(excluded, code) })
	}
	return all
}

// pickupStateTax is pickup-points.md "Tax": the countries where the store's tax depends on a state no
// pickup point's postcode tells. keyed are the countries of the tax rates that name a state; a rate with a
// state and no country ("") applies wherever the store ships. Spain, the United States and Canada are not
// among them: their postcodes tell the state.
func pickupStateTax(keyed, shipTo []string) ([]string, bool) {
	anywhere := slices.Contains(keyed, "")
	out := slices.Clone(keyed)
	if anywhere {
		out = append(out, shipTo...)
	}
	out = slices.DeleteFunc(out, func(code string) bool { return slices.Contains([]string{"", "US", "ES", "CA"}, code) })
	slices.Sort(out)
	return slices.Compact(out), anywhere
}

// marketRow is what shipping reads of one market of the store's markets document.
type marketRow struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Primary     bool     `json:"primary"`
	Active      *bool    `json:"active"`
	Countries   []string `json:"countries"`
	ParentID    string   `json:"parent_id"`
	Inheritance struct {
		Currency       string `json:"currency"`
		Catalogs       string `json:"catalogs"`
		DomainLanguage string `json:"domain_language"`
		Shipping       string `json:"shipping"`
	} `json:"inheritance"`
}

// active: a market without the switch is active, and Store default always is.
func (r marketRow) active() bool { return r.Primary || r.Active == nil || *r.Active }

// custom reports whether the market has its own shipping options (shipping.md "Shipping source"): Store
// default always, another market when its policy says so. A market without a stored policy follows its
// parent.
func (r marketRow) custom() bool { return r.Primary || r.Inheritance.Shipping == "custom" }

// storefront is market-inheritance.md "Storefront markets and destinations", by the rule the Storefront
// routes with: Store default, or an active market of whole countries that keeps its own currency, catalogs
// or domain and languages.
func (r marketRow) storefront() bool {
	if r.Primary {
		return true
	}
	if !r.active() || slices.ContainsFunc(r.Countries, func(c string) bool { return strings.Contains(c, ":") }) {
		return false
	}
	p := r.Inheritance
	return p.Currency != "inherit" || p.Catalogs != "inherit" || p.DomainLanguage != "inherit"
}

// shippingMarkets are the store's markets as shipping sees them, in the document's order: each with its
// shipping policy, the market whose options it quotes and the storefront its shoppers buy in. raw is
// store_markets.markets; parent_id is the one the document holds, as the Storefront reads it. A store that
// never saved its markets has Store default alone, selling in the country of its address.
func shippingMarkets(raw []byte, baseCountry string) ([]Market, error) {
	var rows []marketRow
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, ErrMarketsDocument
		}
	}
	if len(rows) == 0 {
		rows = []marketRow{defaultMarket(baseCountry)}
	}
	byID := make(map[string]marketRow, len(rows))
	primary := ""
	for _, r := range rows {
		if _, seen := byID[r.ID]; seen || r.ID == "" {
			return nil, ErrMarketsDocument
		}
		byID[r.ID] = r
		if r.Primary {
			primary = r.ID
		}
	}
	// nearest is the first market, walking up from id, that fits; Store default when none does.
	nearest := func(id string, fits func(marketRow) bool) string {
		for range len(rows) {
			r, ok := byID[id]
			if !ok {
				break
			}
			if fits(r) {
				return r.ID
			}
			id = r.ParentID
		}
		return primary
	}
	out := make([]Market, 0, len(rows))
	for _, r := range rows {
		m := Market{ID: r.ID, Name: r.Name, Primary: r.Primary, Active: r.active(), Countries: append([]string{}, r.Countries...), ParentID: r.ParentID, Shipping: "inherit"}
		if r.custom() {
			m.Shipping = "custom"
		}
		m.StorefrontID = nearest(r.ID, marketRow.storefront)
		// An inactive market's options are not quoted: its descendants look further up.
		m.SourceID = nearest(r.ID, func(a marketRow) bool { return a.active() && a.custom() })
		out = append(out, m)
	}
	return out, nil
}

// defaultMarket is Store default before the store saved its markets: named after the country of the
// store's address and selling there.
func defaultMarket(baseCountry string) marketRow {
	row := marketRow{ID: "primary", Name: "Primary", Primary: true, Countries: []string{}}
	if c, ok := knownCountry(baseCountry); ok {
		row.ID, row.Name, row.Countries = strings.ToLower(c.Code), c.Name, []string{c.Code}
	}
	return row
}
