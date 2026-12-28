package cart

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestOrderAllocationsMatchQuote(t *testing.T) {
	s := newShop(t)
	first := s.Product("First", "first", "3")
	second := s.Product("Second", "second", "2")
	s.Exec(`INSERT INTO commerce.discounts(title,method,status,starts_at,definition) VALUES ('One off','automatic','active',now(),'{"version":1,"action":{"kind":"fixed","amount_minor":100}}')`)
	_, token := s.add(t, "", first, 1)
	s.add(t, token, second, 1)
	q := s.addressed(t, token).Cart
	if q.DiscountTotal != 100 || len(q.Items) != 2 {
		t.Fatalf("quote %+v", q)
	}
	_, err := s.submit(t, s.visit(token), q.Total, "cod")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range q.Items {
		if n := s.Count(`SELECT count(*) FROM commerce.order_discount_allocations a JOIN commerce.order_lines l ON l.id=a.order_line_id WHERE l.product_id=$1 AND a.amount_minor=$2`, item.ID, item.Subtotal-item.Total); n != 1 {
			t.Fatalf("allocation missing for %s", item.Title)
		}
	}
}

func TestGiftLineIsZeroPricedAndReservesStock(t *testing.T) {
	s := newShop(t)
	parent := s.Variable("Gift", "gift", "Size", "Small")
	variant := s.Variant(parent, "Small", "3", "publish")
	s.TrackVariant(variant, 5)
	// Three paid units share the same stock as three potential gift units.
	s.Exec(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition) VALUES(9,'Gift','automatic','active',now(),$1::jsonb)`, fmt.Sprintf(`{"version":2,"action":{"kind":"gift_loop","gift_variant":%d,"buy":1,"get":1}}`, variant))
	_, token := s.add(t, "", variant, 3)
	q := s.addressed(t, token).Cart
	if len(q.Items) != 2 || !q.Items[1].IsGift || q.Items[1].Quantity != 2 || q.Items[1].Total != 0 {
		t.Fatalf("gift missing: %+v", q)
	}
	if len(q.Problems) != 1 || q.Problems[0].Code != "gift_shortfall" {
		t.Fatalf("shortfall missing: %+v", q.Problems)
	}
	raw, _ := json.Marshal(q.Problems[0])
	if !strings.Contains(string(raw), `"amount_minor":300`) || !strings.Contains(string(raw), `"currency":"USD"`) {
		t.Fatalf("missing shortfall value: %s", raw)
	}
	if _, err := s.submit(t, s.visit(token), q.Total, "cod"); err != nil {
		t.Fatal(err)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.order_lines l JOIN commerce.order_discount_allocations a ON a.order_line_id=l.id WHERE l.variant_id=$1 AND l.quantity=2 AND l.unit_price=0 AND l.total_net=0 AND a.discount_id=9 AND a.amount_minor=600 AND a.is_gift`, variant); n != 1 {
		t.Fatal("gift line or attribution missing")
	}
	if qty := s.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id=$1`, variant); qty != 0 {
		t.Fatal(qty)
	}
	if n := s.Count(`SELECT sum(occupied_quantity) FROM commerce.order_discount_allocations WHERE discount_id=9`); n != 2 {
		t.Fatal(n)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.order_notes WHERE event_key='discount-gift-shortfalls' AND kind='gift_shortfalls' AND params='{"9":"1"}'::jsonb AND body::jsonb='{"9":1}'`); n != 1 {
		t.Fatal("shortfall ledger missing")
	}
}

func TestGiftShortfallWithoutIssuanceStillAllowsCheckout(t *testing.T) {
	s := newShop(t)
	paid := s.Product("Book", "book", "3")
	parent := s.Variable("Gift", "gift", "Size", "Small")
	gift := s.Variant(parent, "Small", "5", "publish")
	s.TrackVariant(gift, 0)
	s.Exec(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition) VALUES(9,'Gift','automatic','active',now(),$1::jsonb)`, fmt.Sprintf(`{"version":2,"action":{"kind":"gift_loop","gift_variant":%d,"buy":1,"get":1}}`, gift))
	_, token := s.add(t, "", paid, 2)
	q := s.addressed(t, token).Cart
	if len(q.Items) != 1 || len(q.Problems) != 1 || q.Problems[0].Code != "gift_shortfall" {
		t.Fatal(q)
	}
	if _, err := s.submit(t, s.visit(token), q.Total, "cod"); err != nil {
		t.Fatal(err)
	}
	if s.Count(`SELECT count(*) FROM commerce.discount_redemptions`) != 0 || s.Count(`SELECT count(*) FROM commerce.order_notes WHERE event_key='discount-gift-shortfalls' AND body::jsonb='{"9":2}'`) != 1 {
		t.Fatal("expected only a shortfall for the unissued gift")
	}
}

func TestGiftVariantsShareParentStockAtCheckout(t *testing.T) {
	s := newShop(t)
	paid := s.Product("Book", "book", "4")
	parent := s.Variable("Gift", "gift", "Size", "Small", "Large")
	small := s.Variant(parent, "Small", "0", "publish")
	large := s.Variant(parent, "Large", "3", "publish")
	s.TrackProduct(parent, 3)
	for i, variant := range []int64{small, large} {
		def := fmt.Sprintf(`{"version":2,"action":{"kind":"gift_loop","gift_variant":%d,"buy":1,"get":1,"max_uses":2}}`, variant)
		s.Exec(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,combinable,definition) VALUES($1,'Gift','automatic','active',now(),true,$2::jsonb)`, i+1, def)
	}
	_, token := s.add(t, "", paid, 4)
	q := s.addressed(t, token).Cart
	if len(q.Items) != 3 || !q.Items[1].IsGift || q.Items[1].ID != small || q.Items[1].Quantity != 2 || !q.Items[2].IsGift || q.Items[2].ID != large || q.Items[2].Quantity != 1 {
		t.Fatalf("shared gifts: %+v", q)
	}
	if _, err := s.submit(t, s.visit(token), q.Total, "cod"); err != nil {
		t.Fatal(err)
	}
	if s.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id=$1`, parent) != 0 ||
		s.Count(`SELECT count(*) FROM commerce.order_discount_allocations WHERE discount_id=1 AND is_gift AND amount_minor=0`) != 1 ||
		s.Count(`SELECT count(*) FROM commerce.order_notes WHERE event_key='discount-gift-shortfalls' AND body::jsonb='{"2":1}'`) != 1 {
		t.Fatal("shared balance, zero-priced issuance or second rule shortfall mismatch")
	}
}

func TestLosingGiftCandidateLeavesNoStockOrRedemption(t *testing.T) {
	s := newShop(t)
	paid := s.Product("Book", "book", "4")
	parent := s.Variable("Gift", "gift", "Size", "Small")
	gift := s.Variant(parent, "Small", "50", "publish")
	s.TrackVariant(gift, 1)
	def := fmt.Sprintf(`{"version":2,"action":{"kind":"gift_loop","gift_variant":%d,"buy":1,"get":1}}`, gift)
	s.Exec(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,combinable,definition) VALUES
		(1,'Gift','automatic','active',now(),false,$1::jsonb),
		(2,'Two off','automatic','active',now(),false,'{"version":1,"action":{"kind":"fixed","amount_minor":200}}')`, def)
	_, token := s.add(t, "", paid, 2)
	q := s.addressed(t, token).Cart
	if len(q.Items) != 1 || q.DiscountTotal != 200 || len(q.Problems) != 0 {
		t.Fatal(q)
	}
	if _, err := s.submit(t, s.visit(token), q.Total, "cod"); err != nil {
		t.Fatal(err)
	}
	if s.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id=$1`, gift) != 1 ||
		s.Count(`SELECT count(*) FROM commerce.discount_redemptions WHERE discount_id=1`) != 0 ||
		s.Count(`SELECT count(*) FROM commerce.order_notes WHERE event_key='discount-gift-shortfalls'`) != 0 {
		t.Fatal("a losing gift trial changed order or inventory")
	}
}

func TestConcurrentCheckoutRecordsShortfallWhenLastGiftIsTaken(t *testing.T) {
	s := newShop(t)
	paid := s.Product("Book", "book", "4")
	s.TrackProduct(paid, 2)
	parent := s.Variable("Gift", "gift", "Size", "Small")
	gift := s.Variant(parent, "Small", "5", "publish")
	s.TrackVariant(gift, 1)
	def := fmt.Sprintf(`{"version":2,"action":{"kind":"gift_loop","gift_variant":%d,"buy":1,"get":1}}`, gift)
	s.Exec(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition) VALUES(9,'Gift','automatic','active',now(),$1::jsonb)`, def)
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		_, token := s.add(t, "", paid, 1)
		q := s.addressed(t, token).Cart
		if len(q.Items) != 2 || !q.Items[1].IsGift {
			t.Fatal(q)
		}
		go func() { <-start; _, err := s.submit(t, s.visit(token), q.Total, "cod"); results <- err }()
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if s.Count(`SELECT count(*) FROM commerce.orders`) != 2 || s.Count(`SELECT count(*) FROM commerce.order_discount_allocations WHERE is_gift`) != 1 ||
		s.Count(`SELECT used FROM commerce.discount_usage WHERE discount_id=9`) != 1 ||
		s.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id=$1`, gift) != 0 ||
		s.Count(`SELECT count(*) FROM commerce.order_notes WHERE event_key='discount-gift-shortfalls' AND body::jsonb='{"9":1}'`) != 1 {
		t.Fatal("expected one gift issuance and one shortage across two orders")
	}
}

func TestSimpleGiftAtCheckout(t *testing.T) {
	s := newShop(t)
	paid := s.Product("Book", "book", "59")
	gift := s.Product("Tote", "tote", "5")
	s.TrackProduct(gift, 1)
	s.Exec(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition) VALUES(9,'Gift','automatic','active',now(),$1::jsonb)`, fmt.Sprintf(`{"version":2,"action":{"kind":"spend_get","threshold":5000,"basis":"after","gift_variant":%d,"get":1}}`, gift))
	_, token := s.add(t, "", paid, 1)
	q := s.addressed(t, token).Cart
	if len(q.Items) != 2 || !q.Items[1].IsGift || q.Items[1].ID != gift {
		t.Fatalf("missing simple gift: %+v", q)
	}
	if _, err := s.submit(t, s.visit(token), q.Total, "cod"); err != nil {
		t.Fatal(err)
	}
	_, token = s.add(t, "", paid, 1)
	q = s.addressed(t, token).Cart
	if len(q.Items) != 1 || len(q.Problems) != 1 || q.Problems[0].Code != "gift_shortfall" {
		t.Fatal(q)
	}
	if _, err := s.submit(t, s.visit(token), q.Total, "cod"); err != nil {
		t.Fatal(err)
	}

}

func TestScopedVolumePricingAtCheckout(t *testing.T) {
	s := newShop(t)
	jar := s.Product("Jar", "jar", "95")
	other := s.Product("Other", "other", "95")
	s.Exec(`INSERT INTO commerce.discounts(title,method,status,starts_at,definition) VALUES('Volume','automatic','active',now(),$1::jsonb)`, fmt.Sprintf(`{"version":2,"action":{"kind":"tiered","variants":[%d],"steps":[{"minimum":2,"amount":8500}]}}`, jar))
	_, token := s.add(t, "", jar, 2)
	s.add(t, token, other, 1)
	q := s.addressed(t, token).Cart
	if q.DiscountTotal != 2000 {
		t.Fatalf("discount %d", q.DiscountTotal)
	}
	if _, err := s.submit(t, s.visit(token), q.Total, "cod"); err != nil {
		t.Fatal(err)
	}
	if s.Count(`SELECT count(*) FROM commerce.order_discount_allocations a JOIN commerce.order_lines l ON l.id=a.order_line_id WHERE l.product_id=$1 AND a.amount_minor=2000 AND a.occupied_quantity=2`, jar) != 1 {
		t.Fatal("missing volume allocation")
	}
}

func TestSimpleProductBundleCodeThroughCheckout(t *testing.T) {
	s := newShop(t)
	a := s.Product("Bottle", "bottle", "38")
	b := s.Product("Pebble", "pebble", "44")
	rule := s.DiscountRule("PAIR", "Pair", fmt.Sprintf(`{"version":2,"action":{"kind":"bundle","components":[{"variant":%d,"quantity":1},{"variant":%d,"quantity":1}],"amount_minor":6900}}`, a, b))
	_, token := s.add(t, "", a, 1)
	apply := func() error {
		_, _, err := s.svc.Cart(t.Context(), s.visit(token), Change{ApplyCode: "PAIR"})
		return err
	}
	if apply() == nil {
		t.Fatal("accepted an incomplete bundle")
	}
	s.add(t, token, b, 1)
	s.Exec("UPDATE commerce.discounts SET status='draft' WHERE id=$1", rule)
	if apply() == nil {
		t.Fatal("accepted a draft code")
	}
	s.Exec("UPDATE commerce.discounts SET status='active' WHERE id=$1", rule)
	if err := apply(); err != nil {
		t.Fatal(err)
	}
	q := s.addressed(t, token).Cart
	if q.DiscountTotal != 1300 || q.Total != 6900+500 {
		t.Fatalf("discount %d, total with shipping %d", q.DiscountTotal, q.Total)
	}
	if _, err := s.submit(t, s.visit(token), q.Total, "cod"); err != nil {
		t.Fatal(err)
	}
	if got := s.Count("SELECT sum(amount_minor) FROM commerce.order_discount_allocations WHERE discount_id=$1", rule); got != 1300 {
		t.Fatalf("recorded discount %d", got)
	}
}
