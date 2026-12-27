package woocompat

import (
	"testing"

	"tabcommerce.io/api/internal/modules/orders"
)

func TestERPOrderCurrencyAndRefundProjection(t *testing.T) {
	o := orders.Order{Currency: "USD", Total: "31.00", TotalTax: "1.00", TotalRefunded: "11.00", LineItems: []orders.LineItem{
		{ID: 1, Quantity: 1, RefundedQuantity: 1, Total: "10.00", TotalTax: "1.00"},
		{ID: 2, Quantity: 1, PendingQuantity: 1, Total: "20.00", TotalTax: "0.00"},
	}}
	r := projectOrder(o)
	a := r["line_items"].([]Object)[0]
	if r["currency"] != "USD" || r["total"] != "31.00" || r["total_tax"] != "1.00" || a["total"] != "10.00" || a["total_tax"] != "1.00" {
		t.Fatal(r)
	}
	if items := pending(o); len(items) != 1 || items[0].LineItemID != 2 || items[0].Quantity != 1 {
		t.Fatal(items)
	}
}
