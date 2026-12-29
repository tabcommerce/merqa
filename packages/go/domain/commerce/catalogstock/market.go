package catalogstock

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/commerce/pricing"
)

var ErrUnavailable = errors.New("catalog unavailable")

// Market is the money and price-catalog lineage a storefront market sells in.
// A store without markets sells in its own currency at its own prices.
type Market struct {
	DisplayShop, DisplayCart bool
	DisplayCountry           string
	ID                       string
	Money                    pricing.CatalogMarket
	// Countries the market and the delivery-only markets below it sell to; empty is everywhere.
	Countries []string
	stack     map[string]pricing.CatalogStackMarket
}

// LoadMarket reads the market's money and its catalogs in the caller's
// snapshot. concrete narrows the fixed item prices to the ids being priced;
// none loads every fixed price of the store's catalogs.
func LoadMarket(ctx context.Context, q *Queries, shop NativeShopRow, id string, concrete []int64) (Market, []MarketRow, error) {
	return LoadBuyerMarket(ctx, q, shop, id, concrete, "")
}

// LoadBuyerMarket applies the assigned location catalog after membership has been checked.
func LoadBuyerMarket(ctx context.Context, q *Queries, shop NativeShopRow, id string, concrete []int64, assigned string) (Market, []MarketRow, error) {
	var ids []string
	if assigned != "" {
		ids = []string{assigned}
	}
	return LoadBuyerCatalogs(ctx, q, shop, id, concrete, ids)
}

// LoadBuyerCatalogs overlays an authorized location's catalogs on the explicit
// market lineage. A missing or incompatible assignment invalidates the whole
// snapshot, so a partial read can never grant access to the store default.
func LoadBuyerCatalogs(ctx context.Context, q *Queries, shop NativeShopRow, id string, concrete []int64, assigned []string) (Market, []MarketRow, error) {
	own := Market{Money: pricing.CatalogMarket{Currency: shop.Currency, Rate: "1", Rounding: "none", Decimals: int(shop.PriceDecimals)}}
	own.taxDisplay(shop, nil, MarketRow{})
	doc, err := q.NativeMarkets(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		if id != "" || len(assigned) > 0 {
			return Market{}, nil, ErrUnavailable
		}
		return own, nil, nil
	}
	if err != nil {
		return Market{}, nil, err
	}
	rows, err := MarketRows(doc.Markets)
	if err != nil {
		return Market{}, nil, ErrUnavailable
	}
	if len(rows) == 0 {
		if id != "" || len(assigned) > 0 {
			return Market{}, nil, ErrUnavailable
		}
		return own, rows, nil
	}
	byID := make(map[string]MarketRow, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
		if id == "" && r.Primary {
			id = r.ID
		}
	}
	row, ok := byID[id]
	if !ok || !row.Storefront() {
		return Market{}, nil, ErrUnavailable
	}
	if concrete == nil {
		concrete = []int64{}
	}
	cat, err := q.NativeCatalogs(ctx, concrete)
	if err != nil {
		return Market{}, nil, err
	}
	var defs []struct {
		ID        string   `json:"id"`
		Selection string   `json:"selection"`
		Currency  string   `json:"currency"`
		Decimals  *int     `json:"currency_decimals"`
		Markets   []string `json:"market_ids"`
		Products  []int64  `json:"product_ids"`
		Excluded  []struct {
			Parent int64   `json:"product_id"`
			IDs    []int64 `json:"variant_ids"`
		} `json:"excluded_variants"`
		Adjustment json.Number `json:"price_adjustment_percent"`
	}
	var prices map[string]map[int64]struct {
		Price     *string               `json:"price"`
		CompareAt *string               `json:"compare_at_price"`
		Tiers     []pricing.CatalogTier `json:"quantity_prices"`
	}
	if json.Unmarshal(cat.Catalogs, &defs) != nil || json.Unmarshal(cat.ItemPrices, &prices) != nil {
		return Market{}, nil, ErrUnavailable
	}
	pending := make(map[string]bool, len(assigned))
	for _, catalog := range assigned {
		if catalog == "" {
			return Market{}, nil, ErrUnavailable
		}
		pending[catalog] = true
	}
	out := Market{ID: id, Money: money(byID, row, shop), stack: make(map[string]pricing.CatalogStackMarket, len(rows))}
	for _, m := range rows {
		node := pricing.CatalogStackMarket{ParentID: m.ParentID, InheritCatalogs: m.Inheritance.Catalogs == "inherit" && !m.Primary}
		for _, c := range defs {
			location := m.ID == id && pending[c.ID]
			regional := !node.InheritCatalogs && node.Direct == nil && slices.Contains(c.Markets, m.ID)
			if !location && !regional {
				continue
			}
			source := money(byID, m, shop)
			if c.Currency != source.Currency || c.Decimals == nil || *c.Decimals != source.Decimals {
				return Market{}, nil, ErrUnavailable
			}
			direct := &pricing.AssignedCatalog{ID: c.ID, Selection: c.Selection, ProductIDs: c.Products, Source: source, Prices: map[int64]pricing.CatalogItemPrice{}}
			if a := c.Adjustment.String(); a != "" && a != "0" {
				direct.AdjustmentPercent = a
			}
			for concreteID, p := range prices[c.ID] {
				item := pricing.CatalogItemPrice{Tiers: p.Tiers}
				if p.Price != nil {
					item.FixedPrice = *p.Price
				}
				if p.CompareAt != nil {
					item.CompareAtPrice = *p.CompareAt
				}
				direct.Prices[concreteID] = item
			}
			if len(c.Excluded) != 0 {
				direct.ExcludedVariants = make(map[int64][]int64, len(c.Excluded))
				for _, ex := range c.Excluded {
					direct.ExcludedVariants[ex.Parent] = ex.IDs
				}
			}
			if location {
				// NativeCatalogs returns creation order, independent of assignment order.
				node.Location = append(node.Location, direct)
				delete(pending, c.ID)
			}
			if regional {
				node.Direct = direct
			}
		}
		out.stack[m.ID] = node
	}
	if len(pending) > 0 {
		return Market{}, nil, ErrUnavailable
	}
	for _, m := range rows {
		if m.IsActive() && StorefrontOf(rows, m.ID) == id {
			for _, c := range m.Countries {
				if !slices.Contains(out.Countries, c) {
					out.Countries = append(out.Countries, c)
				}
			}
		}
	}
	out.taxDisplay(shop, byID, row)
	return out, rows, nil
}

// money is the currency a market sells in: its own, or the nearest market
// above it that owns one.
func money(byID map[string]MarketRow, m MarketRow, shop NativeShopRow) pricing.CatalogMarket {
	for range len(byID) {
		parent, ok := byID[m.ParentID]
		if m.Primary || m.Inheritance.Currency != "inherit" || !ok {
			break
		}
		m = parent
	}
	out := pricing.CatalogMarket{Currency: m.Currency, Rate: m.Rate, Rounding: m.Rounding, Decimals: int(shop.PriceDecimals)}
	if m.CurrencyDecimals != nil {
		out.Decimals = *m.CurrencyDecimals
	}
	if out.Currency == "" {
		out.Currency = shop.Currency
	}
	if out.Rate == "" && out.Currency == shop.Currency {
		out.Rate = "1"
	}
	if out.Rounding == "" {
		out.Rounding = "none"
	}
	return out
}

// StorefrontPrice keeps a published, unpriced variant visible for selection
// without making it purchasable. The second result means listed, whereas
// Price.Visible means the buyer can get a quote. Catalog exclusions still win.
func (m Market) StorefrontPrice(product, variant int64, regular, sale string) (Price, bool, error) {
	if variant == 0 || regular != "" || sale != "" {
		price, err := m.price(product, variant, regular, sale, 1, true)
		return price, price.Visible, err
	}
	if m.stack == nil {
		return Price{}, true, nil
	}
	stack, err := pricing.ResolveCatalogStack(m.stack, m.ID, product, variant)
	listed := len(stack) == 0 || slices.ContainsFunc(stack, func(c pricing.CatalogCandidate) bool { return c.Included })
	return Price{}, listed, err
}

func (m Market) offerInput(product, variant int64, shopPrice string, paid int64) (pricing.CatalogOfferInput, error) {
	in := pricing.CatalogOfferInput{Market: m.Money, ShopPrice: shopPrice, PaidQuantity: paid, Catalogs: []pricing.CatalogCandidate{}}
	if m.stack != nil {
		stack, err := pricing.ResolveCatalogStack(m.stack, m.ID, product, variant)
		if err != nil {
			return pricing.CatalogOfferInput{}, err
		}
		in.Catalogs = stack
	}
	return in, nil
}

// Offer is what one unit costs in this market, in its minor units. Not
// visible: the market's catalogs leave the item out.
func (m Market) Offer(product, variant int64, shopPrice string, paid int64) (pricing.CatalogOffer, error) {
	in, err := m.offerInput(product, variant, shopPrice, paid)
	if err != nil {
		return pricing.CatalogOffer{}, err
	}
	return pricing.ResolveCatalogOffer(in)
}

// Price is an offer in destination minor units. Product pages also request
// the quantity breaks for the same selected catalog.
type Price struct {
	Visible   bool
	Unit      int64
	CompareAt *int64
	CatalogID string
	Tiers     []QuantityPrice
}

type QuantityPrice struct {
	MinimumQuantity int64
	Unit            int64
}

// Price resolves the shop's regular and sale price of one concrete item. An
// item without a price is not sold.
func (m Market) Price(product, variant int64, regular, sale string, paid int64) (Price, error) {
	return m.price(product, variant, regular, sale, paid, false)
}

func (m Market) price(product, variant int64, regular, sale string, paid int64, showTiers bool) (Price, error) {
	current := SellingPrice(regular, sale)
	if current == "" {
		return Price{}, nil
	}
	in, err := m.offerInput(product, variant, current, paid)
	if err != nil {
		return Price{}, err
	}
	offer, err := pricing.ResolveCatalogOffer(in)
	if err != nil || !offer.Visible {
		return Price{}, err
	}
	out := Price{Visible: true, Unit: offer.UnitMinor, CatalogID: offer.CatalogID}
	if current == regular {
		regular = ""
	}
	out.CompareAt, err = in.CompareAt(offer, regular)
	if err != nil {
		return Price{}, err
	}
	if showTiers && offer.CatalogID != "" {
		for _, c := range in.Catalogs {
			if c.ID != offer.CatalogID {
				continue
			}
			// The base offer validated the whole ladder. Resolve each break
			// against the same base without re-scanning all earlier breaks.
			in.Catalogs = []pricing.CatalogCandidate{c}
			for i, tier := range c.Tiers {
				in.Catalogs[0].Tiers = c.Tiers[i : i+1]
				in.PaidQuantity = tier.MinimumQuantity
				atBreak, err := pricing.ResolveCatalogOffer(in)
				if err != nil {
					return Price{}, err
				}
				out.Tiers = append(out.Tiers, QuantityPrice{MinimumQuantity: tier.MinimumQuantity, Unit: atBreak.UnitMinor})
			}
			break
		}
	}
	return out, nil
}

// SellingPrice is the shop price in force: the sale price while it undercuts
// the regular one. Empty: the item has no price.
func SellingPrice(regular, sale string) string {
	r, ok := new(big.Rat).SetString(regular)
	if regular == "" || !ok || r.Sign() < 0 {
		regular, r = "", nil
	}
	s, ok := new(big.Rat).SetString(sale)
	if sale == "" || !ok || s.Sign() < 0 {
		return regular
	}
	if r == nil || s.Cmp(r) < 0 {
		return sale
	}
	return regular
}

// Restriction returns a product allow list when one can be used without
// checking exclusions. Use ListingFilter to also apply variant exclusions.
func (m Market) Restriction() (only []int64, open bool) {
	filter, err := m.ListingFilter()
	if err != nil || !filter.Open && len(filter.Products) == 0 {
		return []int64{-1}, false
	}
	if filter.Open {
		return nil, true
	}
	return filter.Products, false
}

func (m *Market) taxDisplay(shop NativeShopRow, rows map[string]MarketRow, row MarketRow) {
	m.DisplayCountry = shop.BaseCountry
	if len(row.Countries) > 0 {
		m.DisplayCountry = row.Countries[0]
	}
	var settings struct{ Taxes map[string]string }
	_ = json.Unmarshal(shop.CheckoutSettings, &settings)
	effective := func(field string) bool {
		r := row
		for range len(rows) {
			if group := r.Commerce["taxes"]; group.Source == "custom" && group.Values[field] != "" {
				return group.Values[field] == "incl"
			}
			parent, ok := rows[r.ParentID]
			if !ok {
				break
			}
			r = parent
		}
		return shownWithTax(settings.Taxes[field], m.DisplayCountry, shop.PricesIncludeTax)
	}
	m.DisplayShop = effective("display_shop")
	m.DisplayCart = effective("display_cart")
}

// shownWithTax is the store's own answer where no market overrides it: its setting, else what its country expects.
func shownWithTax(setting, country string, pricesIncludeTax bool) bool {
	if setting != "" {
		return setting == "incl"
	}
	return EUCountry(country) || pricesIncludeTax
}

// StoreCartShownWithTax reports whether the store itself shows a cart's amounts with tax: the basis of an order
// placed outside any market, such as one the merchant writes. checkoutSettings is store_settings.checkout_settings.
func StoreCartShownWithTax(checkoutSettings []byte, baseCountry string, pricesIncludeTax bool) bool {
	var settings struct{ Taxes map[string]string }
	_ = json.Unmarshal(checkoutSettings, &settings)
	return shownWithTax(settings.Taxes["display_cart"], strings.ToUpper(baseCountry), pricesIncludeTax)
}

// EUCountry reports whether the country's default consumer prices include VAT.
func EUCountry(country string) bool {
	switch country {
	case "AT", "BE", "BG", "HR", "CY", "CZ", "DK", "EE", "FI", "FR", "DE", "GR", "HU", "IE", "IT", "LV", "LT", "LU", "MT", "NL", "PL", "PT", "RO", "SK", "SI", "ES", "SE":
		return true
	}
	return false
}
