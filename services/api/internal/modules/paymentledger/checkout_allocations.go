package paymentledger

import (
	"regexp"
	"strconv"
	"strings"

	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
)

const shippingPrefix = "shipping:"

func productKey(id int64) string { return strconv.FormatInt(id, 10) }

func sourceLine(key string) (int64, bool, error) {
	raw, shipping := strings.CutPrefix(key, shippingPrefix)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || productKey(id) != raw {
		return 0, false, ErrRefundConflict
	}
	return id, shipping, nil
}

var nativeRefundAmount = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,8})?$`)

// Original refund amounts use exact currency units, at most fourteen
// significant unit digits, so every line can be refunded without rounding.
func checkoutAllocations(f FrozenCheckout, ids checkoutwire.CheckoutLineIDs) (map[string]Allocation, error) {
	if len(ids.Items) != len(f.Quote.Items) || len(ids.Shipping) != len(f.Quote.Shipping) {
		return nil, ErrCheckoutConflict
	}
	lines, err := checkoutAllocationAmounts(f)
	if err != nil {
		return nil, err
	}
	// Product and delivery IDs occupy independent namespaces.
	out := map[string]Allocation{}
	for i, id := range append(append([]int64{}, ids.Items...), ids.Shipping...) {
		key := productKey(id)
		if i >= len(ids.Items) {
			key = shippingPrefix + productKey(id)
		}
		if _, exists := out[key]; id <= 0 || exists {
			return nil, ErrCheckoutConflict
		}
		// The balance owns the order quantities. The deposit can return
		// money, but never a second copy of an item.
		if f.Quote.PaymentPart == "deposit" {
			lines[i].Quantity = 0
		}
		out[key] = lines[i]
	}
	return out, nil
}

// Verify representability before stock is reserved for the order.
func checkoutAllocationAmounts(f FrozenCheckout) ([]Allocation, error) {
	if f.Scale < 0 || f.Scale > 8 || len(f.Quote.Items) == 0 {
		return nil, ErrCheckoutConflict
	}
	remaining := f.Minor
	units := func(v string) (int64, bool) {
		if !nativeRefundAmount.MatchString(v) {
			return 0, false
		}
		whole, frac, _ := strings.Cut(v, ".")
		frac = strings.TrimRight(frac, "0")
		if len(frac) > f.Scale {
			return 0, false
		}
		digits := whole + frac + strings.Repeat("0", f.Scale-len(frac))
		n, err := strconv.ParseInt(digits, 10, 64)
		if err != nil || n > 99_999_999_999_999 || n > remaining {
			return 0, false
		}
		remaining -= n
		return n, true
	}
	out := make([]Allocation, 0, len(f.Quote.Items)+len(f.Quote.Shipping))
	add := func(qty int64, raw string, rates []checkoutwire.PrepareAmount) bool {
		if qty < 0 || len(rates) > 32 {
			return false
		}
		net, ok := units(raw)
		if !ok {
			return false
		}
		a := Allocation{Quantity: qty, Net: net, Taxes: map[int64]int64{}}
		for _, tax := range rates {
			if _, exists := a.Taxes[tax.Rate]; exists || tax.Rate <= 0 {
				return false
			}
			n, ok := units(tax.Amount)
			if !ok {
				return false
			}
			a.Taxes[tax.Rate] = n
		}
		out = append(out, a)
		return true
	}
	for _, line := range f.Quote.Items {
		if line.Quantity < 1 || !add(line.Quantity, line.Total, line.Taxes) {
			return nil, ErrCheckoutConflict
		}
	}
	for _, line := range f.Quote.Shipping {
		if !add(0, line.Total, line.Taxes) {
			return nil, ErrCheckoutConflict
		}
	}
	if remaining != 0 {
		return nil, ErrCheckoutConflict
	}
	return out, nil
}
