package cart

import "testing"

func TestCancelReleasesUsageExactlyOnce(t *testing.T) {
	for _, state := range []string{"cancelled", "failed"} {
		t.Run(state, func(t *testing.T) {
			db := discountOrders(t, 2, 1, 1)
			if err := tryDiscount(t, db, 1, "buyer"); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, err := db.Exec(t.Context(), `UPDATE commerce.orders SET order_state=$1 WHERE id=1`, state); err != nil {
					t.Fatal(err)
				}
			}
			if err := tryDiscount(t, db, 2, "buyer"); err != nil {
				t.Fatal(err)
			}
			var released, used int
			if err := db.QueryRow(t.Context(), `SELECT count(*) FILTER(WHERE released_at IS NOT NULL AND status='released'),(SELECT used FROM commerce.discount_usage) FROM commerce.discount_redemptions`).Scan(&released, &used); err != nil || released != 1 || used != 1 {
				t.Fatal(released, used, err)
			}
		})
	}
}

func TestRetryFailedDiscountedOrderReclaimsBeforePayment(t *testing.T) {
	db := discountOrders(t, 2, 1, 1)
	if err := tryDiscount(t, db, 1, "buyer"); err != nil {
		t.Fatal(err)
	}
	set := func(id int, state string) error {
		_, err := db.Exec(t.Context(), `UPDATE commerce.orders SET order_state=$2 WHERE id=$1`, id, state)
		return err
	}
	if err := set(1, "failed"); err != nil {
		t.Fatal(err)
	}
	if err := tryDiscount(t, db, 2, "buyer"); err != nil {
		t.Fatal(err)
	}
	if err := set(1, "processing"); err == nil {
		t.Fatal("unavailable usage accepted on retry")
	}
	if err := set(2, "cancelled"); err != nil {
		t.Fatal(err)
	}
	if err := set(1, "processing"); err != nil {
		t.Fatal(err)
	}
	var used int
	if err := db.QueryRow(t.Context(), `SELECT used FROM commerce.discount_usage`).Scan(&used); err != nil || used != 1 {
		t.Fatal(used, err)
	}
}
