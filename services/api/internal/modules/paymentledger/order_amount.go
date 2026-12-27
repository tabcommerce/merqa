package paymentledger

import (
	"maps"

	"tabcommerce.io/domain/commerce/pricing"
)

// OrderAmount uses the remaining original receipt, serialized by the capture lock.
// With no selection all monetary components participate and no item is returned.
type OrderAmount struct {
	Minor    int64
	Items    map[int64]int64
	Shipping bool
	Expected map[string]Allocation
}

func splitRefund(left map[string]Allocation, request OrderAmount) (map[string]Allocation, error) {
	if request.Minor <= 0 {
		return nil, ErrRefundConflict
	}
	for id, n := range request.Items {
		if id <= 0 || n <= 0 || n > left[productKey(id)].Quantity {
			return nil, ErrRefundConflict
		}
	}
	var selected []pricing.RefundBalance
	for key, line := range left {
		id, shipping, err := sourceLine(key)
		if err != nil {
			return nil, err
		}
		var qty int64
		if !shipping {
			qty = request.Items[id]
		}
		if (request.Shipping || len(request.Items) > 0) && qty == 0 && !(request.Shipping && shipping) {
			continue
		}
		selected = append(selected, pricing.RefundBalance{ID: id, Shipping: shipping, Remaining: line.Quantity, Quantity: qty, Net: line.Net, Taxes: line.Taxes})
	}
	shares, excess, err := pricing.SplitRefund(request.Minor, selected)
	if err != nil || excess != 0 {
		return nil, ErrRefundConflict
	}
	out := make(map[string]Allocation, len(shares))
	for _, share := range shares {
		key := productKey(share.ID)
		if share.Shipping {
			key = shippingPrefix + key
		}
		out[key] = Allocation{Quantity: share.Quantity, Net: share.Net, Taxes: share.Taxes}
	}
	// A prepared order cannot be silently repriced against a changed capture.
	if request.Expected != nil && !maps.EqualFunc(request.Expected, out, func(a, b Allocation) bool {
		return a.Net == b.Net && a.Quantity == b.Quantity && maps.Equal(a.Taxes, b.Taxes)
	}) {
		return nil, ErrRefundConflict
	}
	return out, nil
}
