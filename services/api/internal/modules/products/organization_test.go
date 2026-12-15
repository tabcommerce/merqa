package products

import "testing"

func TestNativeProductOrganizationAndPublication(t *testing.T) {
	s, a := catalogFixture(t)
	name, vendor, kind := "Shirt", "Northwind", "Shirts"
	p, err := s.Create(t.Context(), a, ProductInput{Name: &name, Vendor: &vendor, ProductType: &kind, Publication: &ProductPublication{Status: "active", OnlineStore: false}})
	if err != nil || p.Vendor != vendor || p.ProductType != kind || p.Publication.OnlineStore || p.Status != "private" {
		t.Fatal(p, err)
	}
	for _, state := range []string{"draft", "archived"} {
		p, err = s.Update(t.Context(), a, p.ID, ProductInput{Publication: &ProductPublication{Status: state, OnlineStore: true}})
		if err != nil || p.Publication.Status != state || p.Status != "draft" || p.Vendor != vendor {
			t.Fatal(p, err)
		}
	}
	unknown := "invalid"
	if _, err = s.Update(t.Context(), a, p.ID, ProductInput{Status: &unknown, Publication: &ProductPublication{Status: "active"}}); err == nil {
		t.Fatal("ambiguous state accepted")
	}
}
