package reviews

import (
	"errors"
	"testing"
)

func TestLedgerQuantitiesLimitDuplicateProductsAndLeaveNativeOrders(t *testing.T) {
	item := Item{ProductID: 9, Quantity: 2, Published: true, ReviewsAllowed: true}
	purchases := []Purchase{{OrderID: 4, Email: " A@Example.Test ", Status: "completed", Items: []Item{item, item}}, {OrderID: 5, Items: []Item{item}}, {OrderID: 6, Items: []Item{item}}}
	err := ConstrainPurchases(purchases, func(orders []int64, emails []string) ([]byte, error) {
		if len(orders) != 3 || emails[0] != "a@example.test" {
			t.Fatal(orders, emails)
		}
		return []byte(`{"4":{"9":3},"6":{}}`), nil
	})
	if err != nil || purchases[0].Items[0].Quantity != 2 || purchases[0].Items[1].Quantity != 1 || purchases[1].Items[0].Quantity != 2 || purchases[2].Items[0].Quantity != 0 {
		t.Fatal(purchases, err)
	}
	if err := ConstrainPurchases(purchases, func([]int64, []string) ([]byte, error) { return nil, errors.New("unavailable") }); err == nil {
		t.Fatal("lookup failure trusted")
	}
}
