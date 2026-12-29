package pricing

import (
	"encoding/json"
	"errors"
	"slices"
)

var errCatalogPolicy = errors.New("unavailable published catalog policy")

type PublishedCatalogPolicy struct {
	Shop           CatalogMarket // store default binds FX rates to the Woo price currency
	Stack          map[string]CatalogStackMarket
	Public         map[string]CatalogMarket
	Priority       map[string]int
	UnverifiedRate map[string]bool
}

func DecodeCatalogPolicy(markets, catalogs, itemPrices []byte) (PublishedCatalogPolicy, error) {
	var rows []struct {
		ID, Currency, Rate, Rounding string
		RateMode                     string `json:"rate_mode"`
		Countries                    []string
		Decimals                     *int   `json:"currency_decimals"`
		Parent                       string `json:"parent_id"`
		Active, Primary              bool
		Inheritance                  struct {
			Catalogs, Currency string
			Domain             string `json:"domain_language"`
		}
	}
	var defs []struct {
		ID, Selection, Currency string
		Markets                 []string `json:"market_ids"`
		Products                []int64  `json:"product_ids"`
		Excluded                []struct {
			Parent int64   `json:"product_id"`
			IDs    []int64 `json:"variant_ids"`
		} `json:"excluded_variants"`
		Decimals   *int        `json:"currency_decimals"`
		Adjustment json.Number `json:"price_adjustment_percent"`
	}
	var prices map[string]map[int64]CatalogItemPrice
	var policy PublishedCatalogPolicy
	if json.Unmarshal(markets, &rows) != nil || json.Unmarshal(catalogs, &defs) != nil || defs == nil || json.Unmarshal(itemPrices, &prices) != nil {
		return policy, errCatalogPolicy
	}
	policy = PublishedCatalogPolicy{Stack: make(map[string]CatalogStackMarket, len(rows)), Public: make(map[string]CatalogMarket, len(rows)), Priority: make(map[string]int, len(rows))}
	for _, m := range rows {
		if _, duplicate := policy.Stack[m.ID]; duplicate || m.ID == "" || m.Decimals == nil {
			return PublishedCatalogPolicy{}, errCatalogPolicy
		}
		money := CatalogMarket{Currency: m.Currency, Rate: m.Rate, Decimals: *m.Decimals, Rounding: m.Rounding}
		// A child row is not the authority for an inherited rate. Automatic
		// rates additionally require provenance for the current shop currency.
		if m.Inheritance.Currency == "inherit" || m.RateMode != "" && m.RateMode != "manual" {
			if policy.UnverifiedRate == nil {
				policy.UnverifiedRate = make(map[string]bool)
			}
			policy.UnverifiedRate[m.ID] = true
		}
		if m.Primary {
			if policy.Shop.Currency != "" || !m.Active || m.Currency == "" {
				return PublishedCatalogPolicy{}, errCatalogPolicy
			}
			policy.Shop = money
		}
		node := CatalogStackMarket{ParentID: m.Parent, InheritCatalogs: m.Inheritance.Catalogs == "inherit"}
		if m.Active && (m.Primary || !(node.InheritCatalogs && m.Inheritance.Currency == "inherit" && m.Inheritance.Domain == "inherit")) {
			policy.Public[m.ID] = money
			policy.Priority[m.ID] = len(m.Countries)
		}
		for _, c := range defs {
			if node.InheritCatalogs || !slices.Contains(c.Markets, m.ID) {
				continue
			}
			if node.Direct != nil || c.ID == "" || c.Decimals == nil || c.Products == nil || c.Currency != m.Currency || *c.Decimals != *m.Decimals {
				return PublishedCatalogPolicy{}, errCatalogPolicy
			}
			node.Direct = &AssignedCatalog{
				ID: c.ID, Selection: c.Selection, ProductIDs: c.Products, Source: money, AdjustmentPercent: c.Adjustment.String(),
				Prices: prices[c.ID],
			}
			if len(c.Excluded) != 0 {
				node.Direct.ExcludedVariants = make(map[int64][]int64, len(c.Excluded))
				for _, ex := range c.Excluded {
					node.Direct.ExcludedVariants[ex.Parent] = ex.IDs
				}
			}
		}
		// Store default is unrestricted. A custom regional market must have
		// exactly one direct assignment; a partial policy is not unrestricted.
		if m.Primary && node.Direct != nil || !m.Primary && !node.InheritCatalogs && node.Direct == nil {
			return PublishedCatalogPolicy{}, errCatalogPolicy
		}
		policy.Stack[m.ID] = node
	}
	return policy, nil
}

// PublishedOffer is the unit offer visible in a published market at the
// database observation time. Both amounts use destination minor units.
type PublishedOffer struct {
	CatalogOffer
	CompareAt *int64
	Decimals  int
	Currency  string
}

func (p PublishedCatalogPolicy) PublishedOffer(market string, product, variant int64, base BaseOffer, regular string) (PublishedOffer, error) {
	money, ok := p.Public[market]
	if !ok {
		return PublishedOffer{}, errCatalogPolicy
	}
	stack, err := ResolveCatalogStack(p.Stack, market, product, variant)
	if err != nil {
		return PublishedOffer{}, err
	}
	for id := market; id != ""; id = p.Stack[id].ParentID {
		if p.UnverifiedRate[id] {
			return PublishedOffer{}, errCatalogPolicy
		}
	}
	input := CatalogOfferInput{Market: money, Catalogs: stack, ShopPrice: base.Price}
	unit, err := ResolveCatalogOffer(input)
	if err != nil {
		return PublishedOffer{}, err
	}
	out := PublishedOffer{CatalogOffer: unit, Currency: money.Currency, Decimals: money.Decimals}
	if !unit.Visible {
		return out, nil
	}
	if !base.OnSale || base.Override {
		regular = ""
	}
	out.CompareAt, err = input.CompareAt(unit, regular)
	return out, err
}

// CompareAt returns the crossed-out unit in destination minor units. An explicit
// comparison belongs to the same catalog and source currency as the offer.
// Pass a regular shop price only when the base offer is on sale.
func (in CatalogOfferInput) CompareAt(unit CatalogOffer, regular string) (*int64, error) {
	if !unit.Visible {
		return nil, nil
	}
	for _, c := range in.Catalogs {
		if !c.Included || c.ID != unit.CatalogID {
			continue
		}
		if c.CompareAtPrice != "" {
			c.FixedPrice = c.CompareAtPrice
			regular = in.ShopPrice
		}
		// A sale's regular price must use the same assignment, even if
		// another catalog would be cheaper at the regular shop price.
		in.Catalogs = []CatalogCandidate{c}
		break
	}
	if regular == "" {
		return nil, nil
	}
	in.ShopPrice, in.PaidQuantity = regular, 0
	was, err := ResolveCatalogOffer(in)
	if err != nil || was.UnitMinor <= unit.UnitMinor {
		return nil, err
	}
	return &was.UnitMinor, nil
}
