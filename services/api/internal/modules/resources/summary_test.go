package resources

import (
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestPickerDisplaysPlainTitle(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.products(title,slug,product_kind,status,online_store) VALUES('Rock &amp; Roll','rock','simple','active',true)`); err != nil {
		t.Fatal(err)
	}
	rows, _, err := New(Deps{DB: db}).Search(t.Context(), store, "product", "Rock", 1)
	if err != nil || len(rows) != 1 || rows[0].Title != "Rock & Roll" {
		t.Fatalf("rows %+v: %v", rows, err)
	}
}

func TestProductLookupResolvesPublishedVariantsWithoutDuplicatingSearch(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.products(id,title,slug,product_kind,status,online_store) VALUES(1,'Round Jar','jar','variable','active',true);
 INSERT INTO commerce.product_variants(id,product_id,title,sku,status) VALUES(2,1,'Medium','RJ-M','publish'),(3,1,'Large','RJ-L','private')`); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{DB: db})
	rows, err := s.Lookup(t.Context(), store, []Ref{{"product", "2"}, {"product", "1"}, {"product", "3"}})
	if err != nil || len(rows) != 2 || rows[0].ID != "2" || rows[0].Title != "Round Jar - Medium" || rows[0].Subtitle != "RJ-M" || rows[1].ID != "1" {
		t.Fatalf("lookup %+v: %v", rows, err)
	}
	rows, _, err = s.Search(t.Context(), store, "product", "Jar", 1)
	if err != nil || len(rows) != 1 || rows[0].ID != "1" {
		t.Fatalf("search %+v: %v", rows, err)
	}
}
