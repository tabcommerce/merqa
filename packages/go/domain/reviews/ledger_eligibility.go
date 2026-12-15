package reviews

import (
	"encoding/json"
	"errors"
	"strings"
)

// ConstrainPurchases caps a signed Woo purchase by the quantities still owned
// after original-ledger refunds. Missing orders are ordinary Woo purchases.
func ConstrainPurchases(purchases []Purchase, read func([]int64, []string) ([]byte, error)) error {
	if len(purchases) == 0 {
		return nil
	}
	if len(purchases) > 100 {
		return errors.New("review purchase page exceeds 100 orders")
	}
	orders := make([]int64, len(purchases))
	emails := make([]string, len(purchases))
	seen := make(map[int64]bool, len(purchases))
	for n, p := range purchases {
		if p.OrderID <= 0 || seen[p.OrderID] {
			return errors.New("ambiguous review purchase")
		}
		orders[n], emails[n], seen[p.OrderID] = p.OrderID, strings.ToLower(strings.TrimSpace(p.Email)), true
	}
	raw, err := read(orders, emails)
	if err != nil {
		return err
	}
	var remaining map[int64]map[int64]int
	if err = json.Unmarshal(raw, &remaining); err != nil || remaining == nil {
		return errors.New("invalid review purchase quantities")
	}
	for n, p := range purchases {
		products, managed := remaining[p.OrderID]
		if !managed {
			continue
		}
		for i, item := range p.Items {
			available := max(0, min(item.Quantity, products[item.ProductID]))
			purchases[n].Items[i].Quantity = available
			products[item.ProductID] -= available
		}
	}
	return nil
}
