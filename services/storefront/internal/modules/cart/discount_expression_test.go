package cart

import (
	"testing"

	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

func TestCartAndOrderRespectDiscountExpression(t *testing.T) {
	s := newShop(t)
	id := s.Product("Ticket", "cel-ticket", "3")
	s.Exec(`INSERT INTO commerce.discounts(title,method,status,starts_at,definition,expression,combinable)
 SELECT expression,'automatic','active',now(),'{"version":1,"action":{"kind":"fixed","amount_minor":100}}',expression,true
 FROM unnest(ARRAY['!customer.logged_in && cart.subtotal_minor == 300 && cart.lines[0].product_id > 0 && now.getFullYear() > 2000','false','cart.lines[12].quantity > 0']) expression`)
	_, token := s.add(t, "", id, 1)
	q := s.addressed(t, token).Cart
	if q.DiscountTotal != 100 {
		t.Fatalf("cart saved %d, want 100", q.DiscountTotal)
	}
	if _, err := s.submit(t, s.visit(token), q.Total, "cod"); err != nil {
		t.Fatal(err)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.order_discount_allocations WHERE amount_minor=100`); n != 1 {
		t.Fatalf("order allocations %d, want 1", n)
	}
}

func TestCustomerHistoryUsesQuoteCurrencyAndExcludesUnknownRates(t *testing.T) {
	s := newShop(t)
	s.Exec(`INSERT INTO commerce.customers(id,email) VALUES(900,'history@example.test');
 INSERT INTO commerce.orders(customer_id,currency,total_amount,refunded_total,paid_at,exchange_rate,shop_currency,shop_price_decimals) VALUES
 (900,'EUR',12,2,now(),'2','USD',2),(900,'USD',7,1,now(),'1','USD',2),(900,'USD',4,0,NULL,'1','USD',2)`)
	read := func() sqlc.DiscountCustomerHistoryRow {
		t.Helper()
		history, err := sqlc.New(s.DB).DiscountCustomerHistory(t.Context(), sqlc.DiscountCustomerHistoryParams{Customer: 900, QuoteCurrency: "EUR", ShopCurrency: "USD", QuoteRate: "2", Decimals: 2})
		if err != nil {
			t.Fatal(err)
		}
		return history
	}
	if h := read(); !h.Complete || h.OrderCount != 3 || h.SpentMinor != 2200 {
		t.Fatal(h)
	}
	s.Exec(`INSERT INTO commerce.orders(customer_id,currency,total_amount,paid_at,exchange_rate) VALUES (900,'JPY',99999999999999,now(),'0.000000000001')`)
	if h := read(); h.Complete {
		t.Fatalf("unrepresentable paid history was marked complete: %+v", h)
	}
	s.Exec(`DELETE FROM commerce.orders WHERE customer_id=900 AND currency='JPY'`)
	s.Exec(`INSERT INTO commerce.orders(customer_id,currency,total_amount,paid_at) VALUES (900,'JPY',61,now())`)
	if h := read(); h.Complete {
		t.Fatalf("unconvertible paid order yielded complete customer history: %+v", h)
	}
}
