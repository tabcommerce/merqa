package paymentledger

import (
	"math/big"
	"sort"
)

// OrderAmount uses the remaining original receipt, serialized by the capture lock.
// With no selection all monetary components participate and no item is returned.
type OrderAmount struct {
	Minor    int64
	Items    map[int64]int64
	Shipping bool
}

type portion struct {
	id, weight, units int64
	remainder         big.Int
}

func apportion(parts []portion, amount int64) error {
	var total big.Int
	for _, p := range parts {
		if p.weight < 0 {
			return ErrRefundConflict
		}
		total.Add(&total, big.NewInt(p.weight))
	}
	if amount < 0 || total.Cmp(big.NewInt(amount)) < 0 {
		return ErrRefundConflict
	}
	if amount == 0 {
		return nil
	}
	left := amount
	for i := range parts {
		p := &parts[i]
		n := new(big.Int).Mul(big.NewInt(amount), big.NewInt(p.weight))
		n.QuoRem(n, &total, &p.remainder)
		p.units = n.Int64()
		left -= p.units
	}
	sort.Slice(parts, func(i, j int) bool {
		if cmp := parts[i].remainder.Cmp(&parts[j].remainder); cmp != 0 {
			return cmp > 0
		}
		return parts[i].id < parts[j].id
	})
	for i := range left {
		parts[i].units++
	}
	return nil
}

func splitRefund(left map[int64]Allocation, request OrderAmount) (map[int64]Allocation, error) {
	out := map[int64]Allocation{}
	if request.Minor <= 0 {
		return nil, ErrRefundConflict
	}
	for id, n := range request.Items {
		if id <= 0 || n <= 0 || n > left[id].Quantity {
			return nil, ErrRefundConflict
		}
	}
	var lines []portion
	components := map[int64][]portion{}
	for id, line := range left {
		qty := request.Items[id]
		if (request.Shipping || len(request.Items) > 0) && qty == 0 && !(request.Shipping && id < 0) {
			continue
		}
		parts := []portion{{id: 0, weight: line.Net}}
		for rate, tax := range line.Taxes {
			parts = append(parts, portion{id: rate, weight: tax})
		}
		var sum big.Int
		for _, p := range parts {
			if p.weight < 0 {
				return nil, ErrRefundConflict
			}
			sum.Add(&sum, big.NewInt(p.weight))
		}
		if qty > 0 {
			sum.Mul(&sum, big.NewInt(qty))
			sum.Quo(&sum, big.NewInt(line.Quantity))
		}
		if !sum.IsInt64() {
			return nil, ErrRefundConflict
		}
		lines = append(lines, portion{id: id, weight: sum.Int64()})
		components[id] = parts
	}
	if err := apportion(lines, request.Minor); err != nil {
		return nil, err
	}
	for _, line := range lines {
		a := Allocation{Quantity: request.Items[line.id], Taxes: map[int64]int64{}}
		if line.units == 0 && a.Quantity == 0 {
			continue
		}
		parts := components[line.id]
		if err := apportion(parts, line.units); err != nil {
			return nil, err
		}
		for _, p := range parts {
			if p.id == 0 {
				a.Net = p.units
			} else if p.units > 0 {
				a.Taxes[p.id] = p.units
			}
		}
		out[line.id] = a
	}
	return out, nil
}
