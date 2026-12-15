package products

import "testing"

func TestNativeSEOPartialUpdate(t *testing.T) {
	s, a := catalogFixture(t)
	name, title, description, suffix := "Book", "Search title", "Search description", "gift"
	p, e := s.Create(t.Context(), a, ProductInput{Name: &name, SEOTitle: &title, SEODescription: &description, TemplateSuffix: &suffix})
	if e != nil || p.SEOTitle != title || p.SEODescription != description || p.TemplateSuffix != suffix {
		t.Fatal(p, e)
	}
	empty := ""
	p, e = s.Update(t.Context(), a, p.ID, ProductInput{SEOTitle: &empty, TemplateSuffix: &empty})
	if e != nil || p.SEOTitle != "" || p.TemplateSuffix != "" || p.SEODescription != description {
		t.Fatal(p, e)
	}
}
