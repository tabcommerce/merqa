package products

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
)

func TestCategoriesFieldIsProjectedFromCollections(t *testing.T) {
	s, a, p := mappingFixture(t)
	rows, err := s.ConvertSourceCategories(t.Context(), a.StoreID, uuid.New(), sampleCategories(p))
	if err != nil {
		t.Fatal(err)
	}
	got := byCategory(rows)
	// A rule collection is a collection too.
	var smart int64
	if err = s.deps.DB.QueryRow(t.Context(), `INSERT INTO commerce.collections(title,slug,mode,storefront_visible,sort_order,sources)
		VALUES('Stools','stools','automated',true,'title_asc','[{"product_ids":[],"excluded_product_ids":[],"rules":{"match":"all","conditions":[{"field":"title","operator":"eq","value":"stool"}]}}]') RETURNING id`).Scan(&smart); err != nil {
		t.Fatal(err)
	}
	if _, err = s.deps.DB.Exec(t.Context(), `INSERT INTO commerce.collection_products(collection_id,product_id,position,manual) VALUES($1,$2,1,false)`, smart, p[1].ID); err != nil {
		t.Fatal(err)
	}
	field, err := s.CategoriesField(t.Context(), a.StoreID, []int64{p[1].ID, p[2].ID, p[4].ID})
	if err != nil || len(field) != 3 {
		t.Fatal(field, err)
	}
	// Product 2 of the sample is in chairs and sale directly and in furniture through its parent.
	want := []ProjectedCategory{
		{ID: got[10].CollectionID, Name: "Furniture", Slug: "furniture"},
		{ID: got[11].CollectionID, Name: "Chairs", Slug: "chairs"},
		{ID: got[13].CollectionID, Name: "Sale", Slug: "sale"},
		{ID: smart, Name: "Stools", Slug: "stools"},
	}
	if len(field[p[1].ID]) != len(want) {
		t.Fatalf("categories of a product in four collections: %+v", field[p[1].ID])
	}
	for _, w := range want {
		found := false
		for _, c := range field[p[1].ID] {
			found = found || c == w
		}
		if !found {
			t.Errorf("missing %+v in %+v", w, field[p[1].ID])
		}
	}
	if len(field[p[2].ID]) != 3 {
		t.Fatalf("categories of the deepest product: %+v", field[p[2].ID])
	}
	// A product in no collection has an explicit empty list, never a missing or null field.
	raw, _ := json.Marshal(field[p[4].ID])
	if string(raw) != "[]" {
		t.Fatalf("a product without collections: %s", raw)
	}
	// Another store's collections are never projected.
	peerDB := pgtest.IsolatedPool(t)
	other, err := New(Deps{DB: peerDB}).CategoriesField(t.Context(), pgtest.Store(t, peerDB), []int64{p[1].ID})
	if err != nil || len(other[p[1].ID]) != 0 {
		t.Fatal(other, err)
	}
}
