package cart

import "testing"

func TestLastUnitAcrossVariants(t *testing.T) {
	s := newShop(t)
	parent := s.Variable("Shirt", "shirt", "Size", "Small", "Large")
	small := s.Variant(parent, "Small", "4", "publish")
	large := s.Variant(parent, "Large", "4", "publish")
	s.TrackProduct(parent, 5)
	s.Exec("INSERT INTO commerce.stock_locations(location_id,rank,fulfills_online) VALUES(0,0,false) ON CONFLICT DO NOTHING")
	s.Exec("INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES($1,0,-1) ON CONFLICT (owner_id,location_id) DO UPDATE SET quantity=-1", parent)
	s.Exec("INSERT INTO commerce.stock_holds(owner_id,location_id,quantity) VALUES($1,1,2),($1,NULL,1)", parent)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, id := range []int64{small, large} {
		if _, _, e := s.svc.Cart(t.Context(), s.visit(""), Change{Add: id, Quantity: 2}); refused(e) != "insufficient_stock" {
			t.Fatalf("expected final unit limit: %v", e)
		}
		cart, token := s.add(t, "", id, 1)
		if len(cart.Items) != 1 || cart.Items[0].Quantity != 1 {
			t.Fatalf("expected one available unit: %+v", cart)
		}
		total := s.addressed(t, token).Cart.Total
		go func() { <-start; _, e := s.submit(t, s.visit(token), total, "cod"); results <- e }()
	}
	close(start)
	wins := 0
	for range 2 {
		e := <-results
		if e == nil {
			wins++
		} else if refused(e) != "out_of_stock" {
			t.Errorf("unexpected error: %v", e)
		}
	}
	if wins != 1 || s.Count("SELECT commerce.online_stock($1)", parent) != 0 || s.Count("SELECT sum(delta) FROM commerce.stock_movements WHERE owner_id=$1", parent) != -1 {
		t.Fatalf("shared final unit sold %d times", wins)
	}
}
