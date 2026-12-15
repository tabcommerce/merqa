package cart

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/platform/pgtest"
)

func discountOrders(t *testing.T, n, limit, per int) *pgxpool.Pool {
	t.Helper()
	db := pgtest.Pool(t)
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition,usage_limit,per_customer_limit) VALUES(1,'offer','automatic','active',now(),'{"version":1}',NULLIF($1::int,0),NULLIF($2::int,0))`, limit, per); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.orders(id,order_state) SELECT i,'pending' FROM generate_series(1,$1::int) i`, n); err != nil {
		t.Fatal(err)
	}
	return db
}
func tryDiscount(t *testing.T, db *pgxpool.Pool, order int64, customer string) error {
	ctx := t.Context()
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return claimDiscount(ctx, tx, order, 1, 1, 0, customer) })
}
func concurrentDiscounts(t *testing.T, n, limit, per, want int) {
	db := discountOrders(t, n, limit, per)
	results := make(chan error, n)
	for i := 1; i <= n; i++ {
		go func() {
			key := fmt.Sprint(i)
			if per > 0 {
				key = discountCustomer(0, []string{" Buyer@SHOP.test ", "buyer@shop.test"}[i%2])
			}
			results <- tryDiscount(t, db, int64(i), key)
		}()
	}
	successes := 0
	for range n {
		err := <-results
		if err == nil {
			successes++
		} else if !errors.Is(err, errDiscountUnavailable) {
			t.Fatal(err)
		}
	}
	if successes != want {
		t.Fatalf("%d successful claims, want %d", successes, want)
	}
}
func TestFiftyConcurrentOrdersClaimExactlyTen(t *testing.T) {
	s := newShop(t)
	id := s.Product("Ticket", "ticket", "3")
	s.Exec(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition,usage_limit) VALUES (9,'Tickets','code','active',now(),'{"version":1,"action":{"kind":"fixed","amount_minor":100}}',10)`)
	s.Exec(`INSERT INTO commerce.discount_codes(discount_id,code) VALUES(9,'TEN')`)
	start := make(chan struct{})
	outcomes := make(chan error, 50)
	for range 50 {
		_, token := s.add(t, "", id, 1)
		if _, _, err := s.svc.Cart(t.Context(), s.visit(token), Change{ApplyCode: "ten"}); err != nil {
			t.Fatal(err)
		}
		expected := s.addressed(t, token).Cart.Total
		go func() { <-start; _, err := s.submit(t, s.visit(token), expected, "cod"); outcomes <- err }()
	}
	close(start)
	successes := 0
	for range 50 {
		err := <-outcomes
		if err == nil {
			successes++
		} else if code := refused(err); code != "discount_unavailable" && code != "total_changed" && code != "coupon_invalid" {
			t.Errorf("unexpected refusal: %v", err)
		}
	}
	if successes != 10 || s.Count(`SELECT used FROM commerce.discount_usage WHERE discount_id=9`) != 10 || s.Count(`SELECT count(*) FROM commerce.discount_redemptions WHERE discount_id=9 AND code_id IS NOT NULL AND status='claimed'`) != 10 {
		t.Fatalf("successful orders: %d", successes)
	}
}
func TestPerCustomerLimitUnderConcurrency(t *testing.T) { concurrentDiscounts(t, 2, 0, 1, 1) }
func TestSingleCodeReplayDoesNotDoubleClaim(t *testing.T) {
	s := newShop(t)
	id := s.Product("Ticket", "ticket", "3")
	s.Exec(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition,usage_limit) VALUES (9,'Tickets','code','active',now(),'{"version":1,"action":{"kind":"fixed","amount_minor":100}}',1)`)
	s.Exec(`INSERT INTO commerce.discount_codes(discount_id,code) VALUES(9,'ONE')`)
	_, token := s.add(t, "", id, 1)
	if _, _, err := s.svc.Cart(t.Context(), s.visit(token), Change{ApplyCode: "one"}); err != nil {
		t.Fatal(err)
	}
	expected := s.addressed(t, token).Cart.Total
	var order string
	for range 2 {
		out, err := s.submit(t, s.visit(token), expected, "cod")
		if err != nil {
			t.Fatal(err)
		}
		if order != "" && out.Order.ID != order {
			t.Fatal("replay placed another order")
		}
		order = out.Order.ID
	}
	if s.Count(`SELECT used FROM commerce.discount_usage WHERE discount_id=9`) != 1 || s.Count(`SELECT count(*) FROM commerce.discount_redemptions WHERE code_id IS NOT NULL`) != 1 {
		t.Fatal("replay duplicated usage")
	}
}
