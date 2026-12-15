package shipping

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"

	"tabcommerce.io/domain/commerce/pricing"
)

var (
	shippingNumber = regexp.MustCompile(`^[0-9]{1,10}(\.[0-9]{1,6})?$`)
	marketRate     = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,10})?$`)
)

var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

func shippingDecimal(s string) (*big.Rat, error) {
	if !shippingNumber.MatchString(s) {
		return nil, fmt.Errorf("invalid shipping decimal")
	}
	n, _ := new(big.Rat).SetString(s)
	return n, nil
}

// Multiply store-currency major units by this factor for exact destination
// minor units. Unlike product prices, shipping has no catalog rounding rule.
func minorScale(m pricing.CatalogMarket) (*big.Rat, error) {
	if !currencyCode.MatchString(m.Currency) || m.Decimals < 0 || m.Decimals > 4 || !marketRate.MatchString(m.Rate) {
		return nil, fmt.Errorf("invalid shipping market money")
	}
	n, _ := new(big.Rat).SetString(m.Rate)
	if n.Sign() <= 0 {
		return nil, fmt.Errorf("invalid shipping FX rate")
	}
	scale := [...]int64{1, 10, 100, 1000, 10000}
	return n.Mul(n, big.NewRat(scale[m.Decimals], 1)), nil
}

// All monetary inputs are nonnegative; FloatString(0) rounds half up without
// converting to binary floating point. Reject overflow instead of truncating.
func roundedInt64(n *big.Rat) (int64, error)        { return strconv.ParseInt(n.FloatString(0), 10, 64) }
func convertMinor(n, scale *big.Rat) (int64, error) { return roundedInt64(new(big.Rat).Mul(n, scale)) }

func (r Rate) storeCost(weight *big.Rat, value int64, fx *big.Rat) (*big.Rat, error) {
	if r.Type == "flat" {
		return shippingDecimal(r.Cost)
	}
	if r.Type != "amount" && r.Type != "weight" {
		return nil, fmt.Errorf("unknown shipping rate type")
	}
	// Amount thresholds are compared after FX at request precision. Weight is
	// never converted. A blank upper bound is open; a band gap has no cost.
	compare := func(bound string) (int, error) {
		n, err := shippingDecimal(bound)
		if err != nil {
			return 0, err
		}
		if r.Type == "weight" {
			return weight.Cmp(n), nil
		}
		minor, err := convertMinor(n, fx)
		if err != nil {
			return 0, err
		}
		return cmp.Compare(value, minor), nil
	}
	for _, b := range r.Bands {
		lo, err := compare(b.Minimum)
		if err != nil {
			return nil, err
		}
		if lo < 0 {
			continue
		}
		if b.Maximum != "" {
			hi, err := compare(b.Maximum)
			if err != nil {
				return nil, err
			}
			if hi >= 0 {
				continue
			}
		}
		return shippingDecimal(b.Cost)
	}
	return nil, nil
}

// Split major-unit micros into the displayed minor amount and the signed
// remainder. Avoid multiplying a rounded-up amount back past MaxInt64.
func splitMinor(micros, unit int64) (minor, remainder int64) {
	minor, remainder = micros/unit, micros%unit
	if 2*remainder >= unit {
		return minor + 1, remainder - unit
	}
	return minor, remainder
}

func (q *NativeQuote) setAmounts(netMinor *big.Rat, rates []pricing.NativeRate, atSubtotal bool) error {
	if len(rates) > 8 {
		return fmt.Errorf("too many shipping tax rates")
	}
	unit := [...]int64{1_000_000, 100_000, 10_000, 1000, 100}[q.Decimals]
	net := new(big.Rat).Mul(netMinor, big.NewRat(unit, 1))
	if !net.IsInt() || !net.Num().IsInt64() {
		return fmt.Errorf("shipping cost not representable in major-unit micros")
	}
	c := &q.Checkout
	c.RateCost = net.Num().Int64()
	c.ShippingTotal = c.RateCost // one native package, never one charge per warehouse
	c.RateTaxes = make(map[int64]int64, len(rates))
	q.TaxByRate = make(map[int64]int64, len(rates))
	exact := new(big.Rat)
	for _, compound := range []bool{false, true} {
		for _, r := range rates {
			if r.Compound != compound {
				continue
			}
			if _, dup := q.TaxByRate[r.ID]; dup || r.ID <= 0 || r.PercentE4 < 0 || r.PercentE4 > 1_000_000 {
				return fmt.Errorf("invalid shipping tax rate")
			}
			base := new(big.Rat).Set(net)
			if compound {
				base.Add(base, exact)
			}
			tax := base.Mul(base, big.NewRat(r.PercentE4, 1_000_000))
			exact.Add(exact, tax)
			// WC_Tax::calc_exclusive_tax rounds each rate only after using
			// its unrounded value in subsequent compound bases.
			micros, err := roundedInt64(tax)
			if err != nil {
				return fmt.Errorf("shipping rate tax exceeds major-unit micros")
			}
			minor, _ := splitMinor(micros, unit)
			q.TaxByRate[r.ID] = minor
			if c.RateCost > 0 { // WC_Shipping_Method::add_rate skips taxes on a free rate
				c.RateTaxes[r.ID] = micros
			}
			if !atSubtotal {
				if minor > math.MaxInt64/unit {
					return fmt.Errorf("rounded shipping tax exceeds major-unit micros")
				}
				micros = minor * unit
			}
			if micros > math.MaxInt64-c.ShippingTax {
				return fmt.Errorf("order shipping tax exceeds major-unit micros")
			}
			c.ShippingTax += micros
		}
	}
	var costRest, taxRest int64
	q.CostMinor, costRest = splitMinor(c.ShippingTotal, unit)
	q.TaxMinor, taxRest = splitMinor(c.ShippingTax, unit)
	q.remainder = (costRest + taxRest) * (1_000_000 / unit)
	return nil
}

// TaxOnCharge taxes a shipping charge that was not quoted from the store's shipping options, such as one a
// merchant types on an order: the same exclusive tax, compounding and rounding as a quoted rate. A free
// charge carries no tax.
func TaxOnCharge(netMinor int64, decimals int, rates []pricing.NativeRate) (taxMinor int64, byRate map[int64]int64, err error) {
	if decimals < 0 || decimals > 4 || netMinor < 0 {
		return 0, nil, fmt.Errorf("shipping charge not representable")
	}
	if netMinor == 0 {
		return 0, map[int64]int64{}, nil
	}
	q := NativeQuote{Decimals: decimals}
	if err := q.setAmounts(new(big.Rat).SetInt64(netMinor), rates, false); err != nil {
		return 0, nil, err
	}
	return q.TaxMinor, q.TaxByRate, nil
}

// DiscountCharge reduces the selected tax-inclusive delivery charge by integer
// minor units. Keep the checkout and per-rate representations on the same basis.
func (q *NativeQuote) DiscountCharge(items pricing.NativeAmounts, saving int64) error {
	_, total, err := q.CartTotals(items)
	if err != nil {
		return err
	}
	gross := total - items.Total
	if saving <= 0 {
		return nil
	}
	if saving >= gross {
		q.WaiveCharge()
		return nil
	}
	ids := slices.Sorted(maps.Keys(q.TaxByRate))
	// Use exact checkout micros for relative weights. This also covers a rate
	// whose individually rounded tax is zero but contributes to aggregate tax.
	weights := []int64{q.Checkout.RateCost}
	for _, id := range ids {
		weights = append(weights, q.Checkout.RateTaxes[id])
	}
	unit := [...]int64{1000000, 100000, 10000, 1000, 100}[q.Decimals]
	amounts, err := pricing.AllocateMinor(gross-saving, weights)
	if err != nil {
		return err
	}
	q.CostMinor = amounts[0]
	q.TaxMinor = 0
	q.remainder = 0
	q.Checkout.ShippingTax = 0
	q.Checkout.RateCost = q.CostMinor * unit
	q.Checkout.ShippingTotal = q.Checkout.RateCost
	for i, id := range ids {
		n := amounts[i+1]
		q.TaxByRate[id] = n
		q.TaxMinor += n
		q.Checkout.RateTaxes[id] = n * unit
		q.Checkout.ShippingTax += n * unit
	}
	parcels := make([]int64, len(q.Shipments))
	for i, s := range q.Shipments {
		parcels[i] = s.PriceMinor
	}
	net, err := pricing.AllocateMinor(q.CostMinor, parcels)
	if err != nil {
		return err
	}
	for i, n := range net {
		q.Shipments[i].PriceMinor = n
	}
	return nil
}

// FixedGrossCharge represents an explicitly supplied all-in delivery charge.
func FixedGrossCharge(gross int64, decimals int) (NativeQuote, error) {
	if !pricing.NativeScaleSupported(decimals) || gross < 0 {
		return NativeQuote{}, fmt.Errorf("invalid fixed shipping charge")
	}
	unit := [...]int64{1000000, 100000, 10000, 1000}[decimals]
	if gross > math.MaxInt64/unit {
		return NativeQuote{}, fmt.Errorf("shipping cost exceeds checkout precision")
	}
	cost := gross * unit
	return NativeQuote{Decimals: decimals, CostMinor: gross, Checkout: CheckoutAmounts{RateCost: cost, ShippingTotal: cost}, Shipments: []ShipmentQuote{{PriceMinor: gross}}}, nil
}
