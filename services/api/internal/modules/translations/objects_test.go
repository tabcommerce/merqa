package translations

import "testing"

func TestAllObjectTypesWriteAndRead(t *testing.T) {
	tx, store := fieldTx(t)
	for _, stmt := range []string{
		"INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(13,'Mug','mug','variable','active')",
		"INSERT INTO commerce.product_variants(id,product_id,title,status) VALUES(13,13,'Large','publish')",
		"INSERT INTO commerce.collections(id,title,slug,mode) VALUES(13,'Mugs','mugs','manual')",
		"INSERT INTO commerce.content_entries(id,title,slug,kind,status) VALUES(13,'About','about','page','publish')",
	} {
		if _, err := tx.Exec(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []string{"product", "product_variant", "collection", "page"} {
		f := ImportField{ObjectType: kind, ObjectID: 13, Field: "title", Locale: "fr_FR", Source: "Source", Value: "Texte"}
		if err := NewWriter(tx).Upsert(t.Context(), []ImportField{f}); err != nil {
			t.Fatal(err)
		}
		state, err := ReadField(t.Context(), tx, FieldTarget{StoreID: store, ObjectType: storageType(kind), ObjectID: f.ObjectID, Locale: f.Locale, Field: f.Field}, SourceField{Text: f.Source})
		if err != nil || state.Value == nil || *state.Value != f.Value || state.Outdated {
			t.Fatalf("%s: %+v %v", kind, state, err)
		}
	}
	t.Run("theme", testThemeTransfer)
}
