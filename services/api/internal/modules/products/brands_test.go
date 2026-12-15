package products

import (
	"testing"
)

func TestBrandAssignmentsRoundTripAndClear(t *testing.T) {
	s, a := catalogFixture(t)
	var id int64
	if err := s.deps.DB.QueryRow(t.Context(), `INSERT INTO commerce.product_brands(name,slug) VALUES('Atelier','atelier') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	name := "Brand"
	ids := []int64{id}
	p, err := s.Create(t.Context(), a, ProductInput{Name: &name, BrandIDs: &ids})
	if err != nil || len(p.Brands) != 1 || p.Brands[0].ID != id {
		t.Fatal(p.Brands, err)
	}
	p, err = s.Update(t.Context(), a, p.ID, ProductInput{})
	if err != nil || len(p.Brands) != 1 {
		t.Fatal(p, err)
	}
	ids = []int64{}
	p, err = s.Update(t.Context(), a, p.ID, ProductInput{BrandIDs: &ids})
	if err != nil || len(p.Brands) != 0 {
		t.Fatal(p, err)
	}
}
