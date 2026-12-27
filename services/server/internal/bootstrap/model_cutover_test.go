package bootstrap

import (
	"net/http"
	"testing"
)

// Exercise the composed server with an owner session. An authentication
// failure on its own would say nothing about whether a route still exists.
func TestRetiredCommerceSurfacesAbsent(t *testing.T) {
	e := startEngine(t)
	if got := e.admin("GET", "markets", nil, nil); got != http.StatusOK {
		t.Fatalf("owner session: %d", got)
	}
	for _, method := range []string{"GET", "PUT"} {
		if got := e.admin(method, "markets/eu/prices", map[string]any{"prices": []any{map[string]any{"product_id": 7, "price": "1"}}}, nil); got != http.StatusNotFound {
			t.Errorf("%s retired market prices: %d", method, got)
		}
	}
	if got := e.admin("PUT", "catalogs/spring/prices", map[string]any{"prices": []any{map[string]any{"product_id": 7, "price": "1"}}}, nil); got != http.StatusUnprocessableEntity {
		t.Errorf("numeric price command: %d", got)
	}
	rows, err := e.db.Query(t.Context(), `SELECT table_name,column_name FROM information_schema.columns WHERE table_schema='commerce' AND
 (table_name,column_name) IN (('order_fulfillments','items'),('order_refunds','lines'),('order_refunds','shipping_lines'),('order_lines','refunded_qty'),('catalog_prices','quantity_prices'),('catalog_prices','price'),('catalog_settings','catalogs'))`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var table, col string
		if err := rows.Scan(&table, &col); err != nil {
			t.Fatal(err)
		}
		t.Errorf("retired column %s.%s exists", table, col)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
