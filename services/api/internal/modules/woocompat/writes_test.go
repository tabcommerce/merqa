package woocompat_test

import (
	"strings"
	"testing"
)

func TestWritesGoThroughNativeServices(t *testing.T) {
	f := setup(t)
	for range 2 {
		for _, c := range [][3]string{{"PUT", "orders/710", `{"status":"completed"}`}, {"POST", "orders/710/shipment-trackings", `{"tracking_provider":"DHL","tracking_number":"abc"}`}, {"PUT", "products/810", `{"stock_quantity":17}`}} {
			w := f.call(c[0], c[1], c[2])
			if w.Code/100 != 2 {
				t.Fatal(c[1], w.Code, w.Body.String())
			}
		}
	}
	for _, sql := range []string{`SELECT count(*) FROM commerce.order_fulfillments WHERE order_id=710 AND tracking_number='abc'`, `SELECT count(*) FROM commerce.orders WHERE id=710 AND order_state='completed'`, `SELECT count(*) FROM commerce.inventory_operation_receipts WHERE target_id=810 AND status='applied'`, `SELECT count(*) FROM commerce.stock_movements WHERE owner_id=810 AND owner_total=17`} {
		var n int
		if err := f.db.QueryRow(t.Context(), sql).Scan(&n); err != nil || n != 1 {
			t.Fatal(sql, n, err)
		}
	}
	if w := f.call("PUT", "products/810", `{"stock_quantity":18}`); w.Code != 409 || !strings.Contains(w.Body.String(), "conflict") {
		t.Fatal(w.Code, w.Body.String())
	}
}
