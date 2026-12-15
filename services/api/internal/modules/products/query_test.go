package products

import (
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestCatalogSelectionFiltersBeforePagination(t *testing.T) {
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	for _, stmt := range []string{
		`INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(11,'Shirt','one','simple','draft'), (22,'Shirt two','two','simple','draft')`,
		`INSERT INTO commerce.collections(id,title,mode) VALUES(37,'Shirts','manual')`,
		`INSERT INTO commerce.collection_products(collection_id,product_id) VALUES(37,11), (37,22)`,
	} {
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	s := New(Deps{DB: db})
	ids := []int64{11, 22}
	in := ListQuery{Collection: 37, Page: 1, PerPage: 1, Search: "shirt", IncludeIDs: &ids, ExcludeIDs: []int64{22}, Sort: "title_asc"}
	rows, res, err := s.List(ctx, store, in)
	if err != nil || len(rows) != 1 || rows[0].ID != 11 || res.Total != 1 {
		t.Fatalf("rows %+v res %+v: %v", rows, res, err)
	}
	ids = nil
	rows, res, err = s.List(ctx, store, in)
	if err != nil || len(rows) != 0 || res.Total != 0 {
		t.Fatal("empty selection", rows, res, err)
	}
}
