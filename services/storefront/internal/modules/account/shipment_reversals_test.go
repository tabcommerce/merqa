package account

import (
	"testing"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

func TestAccountExcludesReversedShipments(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.customers(id,email) VALUES(5,'buyer@example.test');
	  INSERT INTO commerce.orders(id,customer_id,order_state) VALUES(8,5,'processing');
	  INSERT INTO commerce.order_fulfillments(order_id,status,tracking_number) VALUES(8,'reversed','OLD')`); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(db)
	check := func(active bool) {
		t.Helper()
		items, err := q.AccountOrders(ctx, sqlc.AccountOrdersParams{CustomerID: 5, PageSize: 10})
		if err != nil || len(items) != 1 || items[0].Shipped != active {
			t.Fatal("account order list", items, err)
		}
		shipments, err := q.NativeOrderFulfillments(ctx, 8)
		if err != nil || !active && len(shipments) != 0 || active && (len(shipments) != 1 || shipments[0].TrackingNumber != "NEW") {
			t.Fatal("account order details", shipments, err)
		}
	}
	check(false)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.order_fulfillments(order_id,status,tracking_number) VALUES(8,'fulfilled','NEW')`); err != nil {
		t.Fatal(err)
	}
	check(true)
}
