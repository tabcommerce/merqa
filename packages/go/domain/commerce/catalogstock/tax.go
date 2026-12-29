package catalogstock

import (
	"context"
	"fmt"
	"math/big"
	"strings"

	"tabcommerce.io/domain/commerce/pricing"
)

const taxRelease = "11.3.1"

func taxClass(slug string) string {
	if slug == "standard" {
		return ""
	}
	return slug
}

// percentE4 reads a percentage ("7.25") as ten-thousandths of a percent.
func percentE4(rate string) (int64, bool) {
	r, ok := new(big.Rat).SetString(rate)
	if !ok || r.Sign() < 0 {
		return 0, false
	}
	r.Mul(r, big.NewRat(10000, 1))
	if !r.IsInt() || !r.Num().IsInt64() || r.Num().Int64() > 1_000_000 {
		return 0, false
	}
	return r.Num().Int64(), true
}

func patterns(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ";") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (q *Queries) TaxRules(ctx context.Context) ([]pricing.TaxRule, map[int64]string, error) {
	names := map[int64]string{}
	taxRows, err := q.NativeTaxRates(ctx)
	if err != nil {
		return nil, nil, err
	}
	rules := make([]pricing.TaxRule, 0, len(taxRows))
	for _, r := range taxRows {
		e4, ok := percentE4(r.Rate)
		if !ok {
			return nil, nil, fmt.Errorf("cart: tax rate %d is not a percentage", r.ID)
		}
		rules = append(rules, pricing.TaxRule{Rate: pricing.NativeRate{ID: r.ID, PercentE4: e4, Compound: r.Compound}, Class: taxClass(r.TaxClass), Country: r.CountryCode,
			State: r.StateCode, Priority: max(int(r.Priority), 1), Shipping: r.Shipping, Postcodes: patterns(r.PostcodePattern), Cities: patterns(r.CityPattern)})
		names[r.ID] = r.Name
	}
	return rules, names, nil
}

func TaxDestination(shop NativeShopRow, delivery, billing pricing.TaxAddress) pricing.TaxAddress {
	base := pricing.TaxAddress{Country: strings.ToUpper(shop.BaseCountry), State: strings.ToUpper(shop.BaseState), City: shop.BaseCity, Postcode: shop.BasePostcode}
	switch shop.TaxBasedOn {
	case "billing":
		if billing.Country != "" {
			return billing
		}
	case "base":
	default:
		if delivery.Country != "" {
			return delivery
		}
	}
	return base
}

// DisplayPrice projects an entered unit price at the market's tax address.
func DisplayPrice(price *Price, shop NativeShopRow, market Market, class string, rules []pricing.TaxRule) error {
	address := TaxDestination(shop, pricing.TaxAddress{Country: market.DisplayCountry}, pricing.TaxAddress{Country: market.DisplayCountry})
	units := []*int64{&price.Unit, price.CompareAt}
	for i := range price.Tiers {
		units = append(units, &price.Tiers[i].Unit)
	}
	for _, unit := range units {
		if unit == nil {
			continue
		}
		amount, err := DisplayAmount(*unit, 1, shop.PricesIncludeTax, market.DisplayShop, market.Money.Decimals, address, class, rules)
		if err != nil {
			return err
		}
		*unit = amount
	}
	return nil
}

// DisplayAmount converts a taxable line between entry and presentation bases.
func DisplayAmount(unit, quantity int64, enteredInclusive, displayInclusive bool, decimals int, address pricing.TaxAddress, class string, rules []pricing.TaxRule) (int64, error) {
	rates, err := pricing.MatchNativeTaxRates(taxRelease, address, taxClass(class), rules, false)
	if err != nil {
		return 0, err
	}
	amounts, err := pricing.PriceNative(pricing.NativeCart{MarketDecimals: &decimals, Inclusive: enteredInclusive, Lines: []pricing.NativeLine{{UnitMinor: unit, Quantity: quantity, Rates: rates}}})
	if err != nil {
		return 0, err
	}
	if displayInclusive {
		return amounts.Total, nil
	}
	return amounts.MerchandiseNet, nil
}

// OnlineOrigin returns a country only when every active online fulfillment
// location has the same known origin. A store address is not proof of origin.
func (q *Queries) OnlineOrigin(ctx context.Context) (string, error) {
	rows, err := q.StockLocations(ctx)
	if err != nil || len(rows) == 0 {
		return "", err
	}
	country := rows[0].CountryCode
	for _, r := range rows[1:] {
		if r.CountryCode != country {
			return "", nil
		}
	}
	return country, nil
}
