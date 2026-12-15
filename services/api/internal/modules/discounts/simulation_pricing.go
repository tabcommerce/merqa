package discounts

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/commerce/catalogstock"
	"tabcommerce.io/domain/commerce/pricing"
)

var ErrSimulationRead = errors.New("simulation catalog, inventory or settlement facts unavailable")
var errUnpricedGift = errors.New("provide unit_minor for a hypothetical gift with no visible catalog price")
var errGiftCurrency = errors.New("specify a market_id in the cart currency or provide unit_minor for each gift")
var errShippingCurrency = errors.New("specify a market_id in the cart currency or provide shipping_minor for hypothetical delivery")

type simulationPricing struct {
	facts    catalogstock.SettlementFacts
	products map[int64]catalogstock.CartProductsRow
	quoted   []SimulationQuotedGift
	// Actual owner surplus when a hypothetical override permits more gifts.
	catalogSurplus map[int64]int64
}

func (s *Service) simulationPricing(ctx context.Context, marketID string, in SimulationCart, cart *pricing.DiscountSnapshot, rules []pricing.DiscountRule) (simulationPricing, error) {
	var p simulationPricing
	overrides := make(map[int64]SimulationGift, len(in.ActionFacts.Gifts))
	for _, g := range in.ActionFacts.Gifts {
		if _, ok := overrides[g.Variant]; ok {
			return p, errors.New("gift variant supplied more than once")
		}
		overrides[g.Variant] = g
	}
	var giftIDs []int64
	for _, r := range rules {
		if id := r.Definition.GiftVariant(); id > 0 && !slices.Contains(giftIDs, id) {
			giftIDs = append(giftIDs, id)
		}
	}
	if s.deps.DB == nil {
		return p, ErrSimulationRead
	}
	err := pgx.BeginTxFunc(ctx, s.deps.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		return p.load(ctx, catalogstock.New(tx), marketID, in, cart, giftIDs, overrides)
	})
	if err != nil && !errors.Is(err, catalogstock.ErrUnavailable) && !errors.Is(err, errGiftCurrency) && !errors.Is(err, errUnpricedGift) {
		return p, fmt.Errorf("%w: %w", ErrSimulationRead, err)
	}
	return p, err
}

func concreteID(l pricing.DiscountLine) int64 {
	if l.Variant > 0 {
		return l.Variant
	}
	return l.ProductID
}

func (p *simulationPricing) load(ctx context.Context, q *catalogstock.Queries, marketID string, in SimulationCart, cart *pricing.DiscountSnapshot, giftIDs []int64, overrides map[int64]SimulationGift) error {
	ids := slices.Clone(giftIDs)
	for _, line := range cart.Lines {
		if id := concreteID(line); id > 0 && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	shop, err := q.NativeShop(ctx)
	if err != nil {
		return err
	}
	market, markets, err := catalogstock.LoadMarket(ctx, q, shop, marketID, ids)
	if err != nil {
		return err
	}
	cart.Market = market.ID
	products, err := q.CartProducts(ctx, ids)
	if err != nil {
		return err
	}
	p.products = make(map[int64]catalogstock.CartProductsRow, len(products))
	var owners []int64
	for _, row := range products {
		if !shop.ManageStockEnabled {
			row.OwnerID = 0
		}
		if row.OwnerID > 0 && !slices.Contains(owners, row.OwnerID) {
			owners = append(owners, row.OwnerID)
		}
		p.products[row.ConcreteID] = row
	}
	paid := map[int64]int64{}
	for i, l := range cart.Lines {
		if row, ok := p.products[concreteID(l)]; ok {
			l.ProductID, l.Variant, l.ProductTags, l.Vendor = row.ProductID, row.VariantID, row.ProductTags, row.Vendor
			paid[row.OwnerID] += l.Quantity
			cart.Lines[i] = l
		}
	}
	billing := in.BillingAddress.taxAddress()
	destination := in.ShippingAddress.taxAddress()
	if destination.Country == "" {
		destination.Country = strings.ToUpper(strings.TrimSpace(in.ActionFacts.Zone))
	}
	if destination.Country == "" {
		destination = billing
	}
	cart.ActionFacts.Zone = destination.Country
	policy, err := q.ShippingPolicy(ctx, markets)
	if err != nil {
		return err
	}
	policy.Country, policy.State, policy.Money = destination.Country, destination.State, market.Money
	stocks, locations, active, err := q.ReadStock(ctx, owners, policy, time.Now(), uuid.Nil, false)
	if err != nil {
		return err
	}
	taxes, _, err := q.TaxRules(ctx)
	if err != nil {
		return err
	}
	p.facts = catalogstock.SettlementFacts{
		Shipping: policy, MarketID: market.ID, Method: cart.ActionFacts.Method, FixedShipping: in.ShippingMinor,
		ShippingTaxClass: shop.ShippingTaxClass, DisplayIncludesTax: market.DisplayCart, Inclusive: len(taxes) > 0 && shop.PricesIncludeTax, TaxRules: taxes,
		TaxAddress: catalogstock.TaxDestination(shop, destination, billing), Stocks: stocks, Locations: locations, Active: active,
	}
	cart.ActionFacts.GiftOwners = map[int64]int64{}
	p.catalogSurplus = map[int64]int64{}
	for _, id := range giftIDs {
		override := overrides[id]
		if override.UnitMinor == nil && market.Money.Currency != cart.Currency {
			return errGiftCurrency
		}
		offer, err := catalogstock.ResolveGift(market, shop.ManageStockEnabled, id, p.products[id], stocks, locations, paid)
		if err != nil {
			return err
		}
		if override.UnitMinor != nil && override.Available != nil {
			row := p.products[id]
			if row.VariantID == id && row.Status == "active" && row.OnlineStore {
				offer.Owner = row.OwnerID
			}
		}
		if override.UnitMinor != nil {
			offer.Stock.UnitMinor = *override.UnitMinor
		} else if !offer.Visible && override.Available != nil && *override.Available > 0 {
			return errUnpricedGift
		}
		if override.Available != nil {
			if offer.Owner > 0 && *override.Available > offer.Stock.Available {
				p.catalogSurplus[offer.Owner] = offer.Stock.Available
			}
			offer.Stock.Available = *override.Available
		}
		if offer.Owner != 0 {
			cart.ActionFacts.GiftOwners[id] = offer.Owner
		}
		cart.ActionFacts.Gifts[id] = offer.Stock
		p.quoted = append(p.quoted, SimulationQuotedGift{Variant: id, UnitMinor: offer.Stock.UnitMinor, Available: offer.Stock.Available, OwnerID: offer.Owner})
	}
	return nil
}

// Quote the full expanded cart: the tax class, weight, inventory route and collections of
// an appended gift can all affect the winning delivery charge.
func (p simulationPricing) settle(action pricing.ActionQuote) (catalogstock.Settlement, error) {
	lines := make([]catalogstock.SettlementLine, len(action.Cart.Lines))
	for i, l := range action.Cart.Lines {
		row := p.products[concreteID(l)]
		lines[i] = catalogstock.SettlementLine{Key: strconv.Itoa(i), Row: row, Owner: row.OwnerID, Quantity: l.Quantity,
			// Native tax is assessed on the extended line base. A hypothetical base
			// need not be evenly divisible by its physical quantity.
			Price: pricing.NativeLine{UnitMinor: l.BaseMinor, Quantity: 1}}
	}
	granted := map[int64]int64{}
	for id, index := range action.GiftLines {
		line := &lines[index]
		line.Key = "gift:" + strconv.FormatInt(id, 10)
		if _, raised := p.catalogSurplus[line.Owner]; raised {
			granted[line.Owner] += line.Quantity
		}
	}
	facts := p.facts
	if len(granted) > 0 {
		// Hypothetical units have no declared warehouse. Keep real units on their
		// original route and let the checkout router place the excess as unassigned.
		facts.Stocks = maps.Clone(facts.Stocks)
		for owner, n := range granted {
			if extra := n - p.catalogSurplus[owner]; extra > 0 {
				stock := facts.Stocks[owner]
				stock.Quantity = min(stock.Quantity, math.MaxInt64-extra) + extra
				facts.Stocks[owner] = stock
			}
		}
	}
	result, err := facts.Settle(lines, pricing.AllocatedPromotions(action.Allocations))
	if err == nil && result.Delivery != nil && facts.FixedShipping == nil && facts.Shipping.Money.Currency != action.Cart.Currency {
		return result, errShippingCurrency
	}
	return result, err
}
