package products

import (
	"testing"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

func catalogFixture(t *testing.T) (*Service, audit.Actor) {
	t.Helper()
	db := pgtest.DB(t)
	return New(Deps{DB: db, Audit: &recordedAudit{}}), audit.Actor{StoreID: pgtest.Store(t, db)}
}
func makeItem(t *testing.T, s *Service, a audit.Actor, name string) Product {
	t.Helper()
	p, err := s.Create(t.Context(), a, ProductInput{Name: &name})
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func TestBatchEditPreservesFieldsAndOrder(t *testing.T) {
	s, a := catalogFixture(t)
	p := makeItem(t, s, a, "Original")
	v := makeItem(t, s, a, "Variable")
	typ := "variable"
	if _, e := s.Update(t.Context(), a, v.ID, ProductInput{Type: &typ}); e != nil {
		t.Fatal(e)
	}
	price := "12.5"
	r, e := s.BatchEdit(t.Context(), a, []BatchEditItem{{p.ID, ProductInput{RegularPrice: &price}}, {v.ID, ProductInput{RegularPrice: &price}}, {v.ID + 100, ProductInput{}}})
	if e != nil || len(r.Rows) != 3 || r.Rows[0].Status != "saved" || r.Rows[1].Status != "failed" || r.Rows[2].Status != "failed" {
		t.Fatal(r, e)
	}
	rows, e := s.BatchRead(t.Context(), a.StoreID, []int64{v.ID, p.ID})
	if e != nil || len(rows) != 2 || rows[0].ID != v.ID || rows[1].Name != "Original" || rows[1].Price != "12.5" {
		t.Fatal(rows, e)
	}
	log := s.deps.Audit.(*recordedAudit)
	if log.writes[len(log.writes)-1].Action != "product.batch_edit" || log.outcomes[len(log.outcomes)-1] == nil {
		t.Fatal(log)
	}
	peerDB := pgtest.IsolatedPool(t)
	peer := New(Deps{DB: peerDB})
	if rows, e := peer.BatchRead(t.Context(), pgtest.Store(t, peerDB), []int64{p.ID}); e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
}
func TestBatchEditRejectsInvalidInput(t *testing.T) {
	s := New(Deps{})
	qty := 1
	for _, items := range [][]BatchEditItem{nil, {{ID: 1}, {ID: 1}}, {{ID: 1, Product: ProductInput{StockQuantity: &qty}}}} {
		if _, e := s.BatchEdit(t.Context(), audit.Actor{}, items); e == nil {
			t.Fatal(items)
		}
	}
}
