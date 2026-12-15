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
