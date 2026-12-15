// Package pricing implements Commerce v2's native, resolved-input amount rules.
package pricing

import (
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
)

const micro int64 = 1_000_000 // WC_Tax::calc_tax receives merchandise amounts in minor units

type NativeRate struct {
	ID        int64
	PercentE4 int64 // units of 0.0001 percent; 7.25% = 72500
	Compound  bool
}

type NativeLine struct {
	UnitMinor, Quantity int64        // resolved unit price in the market currency
	Rates               []NativeRate // resolved applicable rates, in Woo priority order, not ID order
}

type NativeCart struct {
	Lines                      []NativeLine
	Inclusive, RoundAtSubtotal bool
	MarketDecimals             *int // required: zero is a scale, not an absent observation
}

// NativeLineAmounts are in millionths of one market minor unit, as passed by
// WC_Checkout to the order item. Subtotal precedes discounts, Total follows them.
type NativeLineAmounts struct {
	Subtotal, Total int64
	Rates           []LineRateAmounts
}

type LineRateAmounts struct{ ID, Subtotal, Total int64 }

// Except for Lines and the two Micros fields, amounts are market minor units. Tax and
// Total are independently rounded cart observations, not sums of displayed lines.
type NativeAmounts struct {
	Lines                                []NativeLineAmounts
	LineNet                              []int64
	RateTax                              map[int64]int64
	Tax, Total                           int64
	DiscountNetMicros, DiscountTaxMicros int64 // whole-order discount, millionths of a minor unit
	// Keep the rounded merchandise net for amount bands and the fractional
	// part of the payable for a later shipping line in the same quote.
	MerchandiseNet int64
	grossRemainder int64
}

// DeliveryCarry combines two rounding residues in millionths of a minor
// unit. The grand total rounds once, even though each component displays
// independently. A negative half-unit tie still rounds the payable up.
func (a NativeAmounts) DeliveryCarry(shippingRemainder int64) int64 {
	switch r := a.grossRemainder + shippingRemainder; {
	case r >= micro/2:
		return 1
	case r < -micro/2:
		return -1
	default:
		return 0
	}
}

func nearest(n, d int64, tiesDown bool) int64 {
	q, r := n/d, n%d
	if r > d-r || (r == d-r && !tiesDown) {
		q++
	}
	return q
}

// NativeScaleSupported covers default Woo precision with a six-place internal
// rounding precision. Other scales are not established by these vectors.
func NativeScaleSupported(scale int) bool { return scale == 0 || scale == 2 || scale == 3 }

func minorPerMajor(scale int) int64 { return [...]int64{1, 10, 100, 1000}[scale] }

// WC_Cart's public tax and discount setters/getters call NumberUtil::round
// after removing number precision: normalize to six places in MAJOR units,
// then round to market decimals. The per-rate and grand total readouts do not.
func (c NativeCart) roundMajor(n int64, tiesDown bool) int64 {
	units := minorPerMajor(*c.MarketDecimals)
	return nearest(nearest(n, units, false), micro/units, tiesDown)
}

// Compound chains retain their exact tax base; only the returned per-rate
// amounts are rounded to Woo's microcent precision.
func roundedMicro(r *big.Rat) int64 {
	var q, rem big.Int
	q.QuoRem(r.Num(), r.Denom(), &rem)
	if rem.Lsh(&rem, 1).Cmp(r.Denom()) >= 0 {
		q.Add(&q, big.NewInt(1))
	}
	return q.Int64()
}

func lineTaxes(cents int64, rates []NativeRate, inclusive bool) []int64 {
	taxes := make([]int64, len(rates))
	base := cents * micro
	if inclusive {
		gross := big.NewRat(base, 1)
		denom := micro
		// Remove compound taxes in reverse priority before apportioning the
		// remaining gross among all additive rates on their common base.
		for i := len(rates) - 1; i >= 0; i-- {
			r := rates[i]
			if !r.Compound {
				denom += r.PercentE4
				continue
			}
			tax := big.NewRat(r.PercentE4, micro+r.PercentE4)
			tax.Mul(tax, gross)
			taxes[i] = roundedMicro(tax)
			gross.Sub(gross, tax)
		}
		for i, r := range rates {
			if !r.Compound {
				tax := big.NewRat(r.PercentE4, denom)
				taxes[i] = roundedMicro(tax.Mul(tax, gross))
			}
		}
		return taxes
	}
	for i, r := range rates {
		if !r.Compound {
			taxes[i] = cents * r.PercentE4
			base += taxes[i]
		}
	}
	var compoundBase big.Rat
	compoundBase.SetInt64(base)
	for i, r := range rates {
		if r.Compound {
			tax := big.NewRat(r.PercentE4, micro)
			tax.Mul(tax, &compoundBase)
			taxes[i] = roundedMicro(tax)
			compoundBase.Add(&compoundBase, tax)
		}
	}
	return taxes
}

// PriceNative prices merchandise before any discounts.
func PriceNative(c NativeCart) (NativeAmounts, error) {
	out, _, err := PriceNativeAfterPromotions(c, PromotionQuote{})
	return out, err
}

// PriceNativeAfterPromotions applies each rule's line debits before tax rounding.
func PriceNativeAfterPromotions(c NativeCart, q PromotionQuote) (NativeAmounts, map[int64]int64, error) {
	if err := c.validate(); err != nil {
		return NativeAmounts{}, nil, err
	}
	left := make([]int64, len(c.Lines))
	for i, l := range c.Lines {
		left[i] = l.UnitMinor * l.Quantity
	}
	var out NativeAmounts
	net := make(map[int64]int64, len(q.Applied))
	for _, o := range q.Applied {
		if _, dup := net[o.ID]; dup || o.ID < 1 || len(o.LineMinor) != len(left) {
			return NativeAmounts{}, nil, ErrPromotionFacts
		}
		before := slices.Clone(left)
		for i, n := range o.LineMinor {
			if n < 0 || n > left[i] {
				return NativeAmounts{}, nil, ErrPromotionFacts
			}
			left[i] -= n
		}
		net[o.ID], _ = out.addDiscount(c, before, left)
	}
	out.settle(c, left)
	return out, net, nil
}

func (out *NativeAmounts) settle(c NativeCart, left []int64) {
	out.Lines, out.LineNet, out.RateTax = make([]NativeLineAmounts, len(left)), make([]int64, len(left)), make(map[int64]int64)
	var netTotal, taxTotal int64
	var subtotalNet float64
	for i, line := range c.Lines {
		cents := left[i]
		net := cents * micro
		gross := line.UnitMinor * line.Quantity
		taxes := lineTaxes(cents, line.Rates, c.Inclusive)
		before := taxes
		if gross != cents {
			before = lineTaxes(gross, line.Rates, c.Inclusive)
		}
		detail := NativeLineAmounts{Subtotal: gross * micro, Rates: make([]LineRateAmounts, len(taxes))}
		var lineTax float64
		for j, tax := range taxes {
			detail.Rates[j] = LineRateAmounts{line.Rates[j].ID, before[j], tax}
			if c.Inclusive {
				detail.Subtotal -= before[j]
				net -= tax
				lineTax += float64(tax) / float64(micro)
			}
			if !c.RoundAtSubtotal {
				tax = nearest(tax, micro, c.Inclusive) * micro
			}
			out.RateTax[line.Rates[j].ID] += tax
			taxTotal += tax
		}
		detail.Total = net
		out.Lines[i] = detail
		out.LineNet[i] = nearest(net, micro, false)
		if !c.RoundAtSubtotal {
			net = out.LineNet[i] * micro
		} else if c.Inclusive {
			subtotalNet += float64(cents) - lineTax
		}
		netTotal += net
	}
	for id, tax := range out.RateTax {
		out.RateTax[id] = nearest(tax, micro, false)
	}
	out.Tax = c.roundMajor(taxTotal, c.Inclusive)
	out.Total = nearest(netTotal+taxTotal, micro, false)
	out.MerchandiseNet = nearest(netTotal, micro, false)
	if c.RoundAtSubtotal && c.Inclusive {
		// set_cart_contents_total uses wc_format_decimal (sprintf %.6f in
		// major units). Its floating subtotal can land either side of a tie.
		units := minorPerMajor(*c.MarketDecimals)
		formatted := strconv.FormatFloat(subtotalNet/float64(units), 'f', 6, 64)
		majorMicros, _ := strconv.ParseInt(strings.ReplaceAll(formatted, ".", ""), 10, 64) // bounded by validate
		out.MerchandiseNet = nearest(majorMicros, micro/units, false)
	}
	out.grossRemainder = netTotal + taxTotal - out.Total*micro
}

// Bound before multiplication, including free-line quantities. Even eight
// successive 100% taxes grow the cart by at most 256x, so all microcent
// totals (plus up to half a cent per line/rate of rounding) fit int64.
func (c NativeCart) validate() error {
	const maxCents = 1_000_000_000
	if c.MarketDecimals == nil || !NativeScaleSupported(*c.MarketDecimals) {
		return fmt.Errorf("unsupported native market precision")
	}
	if len(c.Lines) < 1 || len(c.Lines) > 1000 {
		return fmt.Errorf("native pricing requires 1..1000 lines")
	}
	var subtotal int64
	definitions := make(map[int64]NativeRate)
	for i, line := range c.Lines {
		if line.Quantity < 1 || line.Quantity > 1_000_000 || line.UnitMinor < 0 || line.UnitMinor > (maxCents-subtotal)/line.Quantity {
			return fmt.Errorf("line %d: quantity or cart amount outside supported bounds", i)
		}
		subtotal += line.UnitMinor * line.Quantity
		if len(line.Rates) > 8 {
			return fmt.Errorf("line %d: more than eight rates", i)
		}
		seen := make(map[int64]bool, len(line.Rates))
		for _, r := range line.Rates {
			if r.ID <= 0 || seen[r.ID] || r.PercentE4 < 0 || r.PercentE4 > micro {
				return fmt.Errorf("line %d: invalid or duplicate tax rate", i)
			}
			if prev, ok := definitions[r.ID]; ok && prev != r {
				return fmt.Errorf("line %d: inconsistent definition of rate %d", i, r.ID)
			}
			definitions[r.ID], seen[r.ID] = r, true
		}
	}

	return nil
}

func (out *NativeAmounts) addDiscount(c NativeCart, before, left []int64) (int64, int64) {
	var net, taxTotal int64
	for i, n := range left {
		cut := before[i] - n
		net += cut * micro
		if cut > 0 {
			for _, tax := range lineTaxes(cut, c.Lines[i].Rates, c.Inclusive) {
				taxTotal += tax
				if c.Inclusive {
					net -= tax
				}
			}
		}
	}
	out.DiscountNetMicros += net
	out.DiscountTaxMicros += taxTotal
	return c.roundMajor(net, true), c.roundMajor(taxTotal, true)
}
