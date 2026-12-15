package products

import "testing"

func TestTagSuggestionsScopedAndRanked(t *testing.T) {
	s, a := catalogFixture(t)
	name := "One"
	tags := []string{"Blue", "Green"}
	first, e := s.Create(t.Context(), a, ProductInput{Name: &name, Tags: &tags})
	if e != nil {
		t.Fatal(e)
	}
	name = "Two"
	tags = []string{"blue"}
	_, e = s.Create(t.Context(), a, ProductInput{Name: &name, Tags: &tags})
	if e != nil {
		t.Fatal(e)
	}
	rows, e := s.Tags(t.Context(), a.StoreID)
	if e != nil || len(rows) != 2 || rows[0].Name != "Blue" || rows[0].Count != 2 || rows[1].Count != 1 {
		t.Fatal(rows, e)
	}
	tags = []string{}
	p, e := s.Update(t.Context(), a, first.ID, ProductInput{Tags: &tags})
	if e != nil || len(p.Tags) != 0 {
		t.Fatal(p, e)
	}
}
