package translations

import "testing"

func TestWriterIsIdempotent(t *testing.T) {
	tx, _ := fieldTx(t)
	if _, err := tx.Exec(t.Context(), `INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(11,'Chair','chair','simple','active')`); err != nil {
		t.Fatal(err)
	}
	w := NewWriter(tx)
	batch := []ImportField{{ObjectType: "product", ObjectID: 11, Field: "title", Locale: "fr_FR", Source: "Chair", Value: "Chaise"}}
	revision := func() string {
		var rev string
		if err := tx.QueryRow(t.Context(), "SELECT revision::text FROM commerce.translation_fields WHERE object_id=11").Scan(&rev); err != nil {
			t.Fatal(err)
		}
		return rev
	}
	if err := w.Upsert(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	before := revision()
	if err := w.Upsert(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	if revision() != before {
		t.Fatal("replay changed revision")
	}
	if err := w.DeleteObject(t.Context(), "product", 11); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := tx.QueryRow(t.Context(), "SELECT count(*) FROM commerce.translation_fields").Scan(&count); err != nil || count != 0 {
		t.Fatalf("rows %d: %v", count, err)
	}
}
