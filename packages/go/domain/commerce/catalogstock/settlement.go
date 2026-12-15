package catalogstock

import (
	"slices"
	"strconv"

	"tabcommerce.io/domain/commerce/inventory"
	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/domain/commerce/shipping"
)

const ShippingMethodPrefix = "merqa_shipping:"

// SettlementFacts is the market, tax and delivery snapshot held fixed while comparing offers.
type SettlementFacts struct {
	MarketID, Method, ShippingTaxClass string
	TaxAddress                         pricing.TaxAddress
	TaxRules                           []pricing.TaxRule
	Inclusive, DisplayIncludesTax      bool
	Shipping                           shipping.NativeRequest
	Stocks                             map[int64]inventory.Stock
	Locations                          []int64
	Active                             int
	// FixedShipping is an optional hypothetical tax-inclusive delivery charge in market minor units.
	FixedShipping *int64
}

type SettlementLine struct {
	Key             string
	Row             CartProductsRow
	Quantity, Owner int64
	Price           pricing.NativeLine
}

func (r CartProductsRow) BackordersAllowed() bool { return r.Backorders != "" && r.Backorders != "no" }

type Settlement struct {
	Amounts               pricing.NativeAmounts
	Net                   map[int64]int64
	Plan                  []inventory.Shipment
	NeedsShipping, Routed bool
	Delivery              *shipping.NativeQuote
	Rates                 []shipping.NativeQuote
	Tax, Total            int64
	// DeliverySavedNet and DeliverySavedTax are what the promotions took off the chosen delivery's cost
	// and its tax. Delivery already has them taken off.
	DeliverySavedNet, DeliverySavedTax int64
}

// Settle prices one alternative, including its gifts, after its allocations. It never mutates the facts.
func (f SettlementFacts) Settle(lines []SettlementLine, promotions pricing.PromotionQuote) (res Settlement, err error) {
	res.Routed = true
	if len(lines) == 0 {
		return res, nil
	}
	c := pricing.NativeCart{MarketDecimals: &f.Shipping.Money.Decimals, Inclusive: f.Inclusive}
	var taxable []string
	var tracked []inventory.RouteLine
	for _, p := range lines {
		res.NeedsShipping = res.NeedsShipping || !p.Row.Virtual
		price := p.Price
		if len(f.TaxRules) > 0 && p.Row.TaxStatus == "taxable" {
			class := taxClass(p.Row.TaxClass)
			price.Rates, err = pricing.MatchNativeTaxRates(taxRelease, f.TaxAddress, class, f.TaxRules, false)
			if err != nil {
				return res, err
			}
			taxable = append(taxable, class)
		}
		c.Lines = append(c.Lines, price)
		if p.Owner > 0 {
			tracked = append(tracked, inventory.RouteLine{Key: p.Key, OwnerID: p.Owner, Quantity: p.Quantity, Backorders: p.Row.BackordersAllowed()})
		}
	}
	var shippingRates []pricing.NativeRate
	if len(f.TaxRules) > 0 {
		shippingRates, err = ShippingTaxRates(f.ShippingTaxClass, taxable, f.TaxAddress, f.TaxRules)
		if err != nil {
			return res, err
		}
	}
	if len(tracked) > 0 {
		res.Plan, res.Routed = inventory.Route(tracked, f.Stocks, f.Locations, f.Active)
	}
	if len(promotions.Applied) > 0 {
		res.Amounts, res.Net, err = pricing.PriceNativeAfterPromotions(c, promotions)
	} else {
		res.Amounts, err = pricing.PriceNative(c)
	}
	if err != nil {
		return res, err
	}
	if err = f.priceDelivery(lines, &res, shippingRates); err != nil {
		return res, err
	}
	if f.FixedShipping != nil {
		// The override already includes tax. Keep the chosen option's identity and
		// feed this charge through the same shipping discount and total calculation.
		fixed, err := shipping.FixedGrossCharge(*f.FixedShipping, f.Shipping.Money.Decimals)
		if err != nil {
			return res, err
		}
		if res.Delivery != nil {
			fixed.OptionID = res.Delivery.OptionID
		}
		res.Delivery = &fixed
	}
	res.Tax, res.Total = res.Amounts.Tax, res.Amounts.Total
	if res.Delivery != nil {
		var saving int64
		for _, offer := range promotions.Applied {
			saving += offer.ShippingMinor
		}
		cost, tax := res.Delivery.CostMinor, res.Delivery.TaxMinor
		if err = res.Delivery.DiscountCharge(res.Amounts, saving); err != nil {
			return res, err
		}
		res.DeliverySavedNet, res.DeliverySavedTax = cost-res.Delivery.CostMinor, tax-res.Delivery.TaxMinor
		res.Tax, res.Total, err = res.Delivery.CartTotals(res.Amounts)
	}
	return res, err
}

func (f SettlementFacts) priceDelivery(lines []SettlementLine, r *Settlement, shippingRates []pricing.NativeRate) error {
	req := f.Shipping
	if !r.NeedsShipping || req.Country == "" || !r.Routed {
		return nil
	}
	req.MerchandiseNetMinor, req.MerchandiseTaxMinor = r.Amounts.MerchandiseNet, r.Amounts.Tax
	req.DisplayIncludesTax, req.TaxRates = f.DisplayIncludesTax, shippingRates
	req.Items = map[string]shipping.NativeItem{}
	loose := shipping.RoutedShipment{}
	for _, p := range lines {
		if p.Row.Virtual {
			continue
		}
		collections := p.Row.Collections
		if collections == nil {
			collections = []int64{}
		}
		req.Items[p.Key] = shipping.NativeItem{Quantity: p.Quantity, UnitWeight: p.Row.Weight, Collections: collections}
		if p.Owner == 0 {
			loose.Lines = append(loose.Lines, shipping.ShipmentItem{Key: p.Key, Quantity: p.Quantity})
		}
	}
	for _, s := range r.Plan {
		routed := shipping.RoutedShipment{LocationID: s.LocationID}
		for _, l := range s.Lines {
			if _, ships := req.Items[l.Key]; ships {
				routed.Lines = append(routed.Lines, shipping.ShipmentItem{Key: l.Key, Quantity: l.Quantity})
			}
		}
		if s.LocationID == 0 {
			loose.Lines = append(loose.Lines, routed.Lines...)
		} else if len(routed.Lines) > 0 {
			req.Shipments = append(req.Shipments, routed)
		}
	}
	if len(loose.Lines) > 0 {
		req.Shipments = append(req.Shipments, loose)
	}
	if f.MarketID == "" || !req.Serves(f.MarketID) {
		return nil
	}
	quotes, err := shipping.QuoteNative(req)
	if err != nil {
		return err
	}
	r.Rates = quotes
	for i := range quotes {
		if f.Method == ShippingMethodPrefix+strconv.FormatInt(quotes[i].OptionID, 10) {
			r.Delivery = &quotes[i]
		}
	}
	if r.Delivery == nil && len(quotes) > 0 {
		r.Delivery = &quotes[0]
	}
	return nil
}

// ShippingTaxRates are the rates a shipping charge is taxed at: those of the class the store names for
// shipping, or, when it inherits, of its taxable items' class (the standard class when any item has it or
// none is taxable, else the first item's). items are the tax classes of the order's taxable items.
func ShippingTaxRates(setting string, items []string, address pricing.TaxAddress, rules []pricing.TaxRule) ([]pricing.NativeRate, error) {
	class := taxClass(setting)
	if setting == "inherit" {
		class = ""
		if len(items) > 0 && !slices.Contains(items, "") {
			class = items[0]
		}
	}
	return pricing.MatchNativeTaxRates(taxRelease, address, class, rules, true)
}
