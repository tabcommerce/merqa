package customdata

import (
	"fmt"
	"testing"

	domain "tabcommerce.io/domain/customdata"
	"tabcommerce.io/platform/pgtest"
)

func TestNativeOwnersMultiline(t *testing.T) {
	for owner, seed := range map[string]string{
		"shop":       "",
		"product":    "INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(7,'Mug','mug','simple','active')",
		"variant":    "INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(8,'Mug','mug','variable','active');INSERT INTO commerce.product_variants(id,product_id) VALUES(7,8)",
		"page":       "INSERT INTO commerce.content_entries(id,kind,status) VALUES(7,'page','draft')",
		"article":    "INSERT INTO commerce.content_entries(id,kind,status) VALUES(7,'article','draft')",
		"collection": "INSERT INTO commerce.collections(id,mode) VALUES(7,'manual')",
		"file":       "INSERT INTO commerce.media_files(id) VALUES(7)",
		"customer":   "INSERT INTO commerce.customers(id) VALUES(7)",
		"order":      "INSERT INTO commerce.orders(id) VALUES(7)",
	} {
		t.Run(owner, func(t *testing.T) {
			db := pgtest.IsolatedPool(t)
			store := pgtest.Store(t, db)
			ctx := t.Context()
			id := "0"
			if seed != "" {
				id = "7"
				if _, err := db.Exec(ctx, seed); err != nil {
					t.Fatal(err)
				}
			}
			w := Metaobjects{DB: db, Usage: domain.ApplyUsage, CursorRoot: "test"}
			create := fmt.Sprintf(`{"idempotency_key":"field","expected_schema_revision":"0","owner_type":%q,"namespace":"custom","key":"note","name":"Note","value_type":"multi_line_text_field"}`, owner)
			if err := w.write(ctx, store, "fields/create", []byte(create), &CDFieldsGetResult{}); err != nil {
				t.Fatal(err)
			}
			get := func() CDMetafieldsGetResult {
				t.Helper()
				var doc CDMetafieldsGetResult
				if err := w.read(ctx, store, "metafields/get", map[string]string{"owner_type": owner, "owner_id": id}, &doc); err != nil {
					t.Fatal(err)
				}
				return doc
			}
			token := ""
			if owner == "customer" {
				token = fmt.Sprintf(`,"edit_token":%q`, get().EditToken)
			}
			patch := fmt.Sprintf(`{"idempotency_key":"patch","expected_schema_revision":"1","owner_type":%q,"owner_id":%q,"expected_revision":"0"%s,"operations":[{"op":"set","namespace":"custom","key":"note","value":"one\ntwo"}]}`, owner, id, token)
			if err := w.write(ctx, store, "metafields/patch", []byte(patch), &CDMetafieldsGetResult{}); err != nil {
				t.Fatal(err)
			}
			if doc := get(); string(doc.Values["custom"]["note"]) != `"one\ntwo"` {
				t.Fatal(doc)
			}
			if table := map[string]string{"collection": "collections", "file": "media_files"}[owner]; table != "" {
				if _, err := db.Exec(ctx, "DELETE FROM commerce."+table+" WHERE id=7"); err != nil {
					t.Fatal(err)
				}
				var count int
				if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.native_metafield_documents WHERE owner_type=$1", owner).Scan(&count); err != nil || count != 0 {
					t.Fatal(count, err)
				}
			}
		})
	}
}
