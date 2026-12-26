package customdata

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	domain "tabcommerce.io/domain/customdata"
	"tabcommerce.io/platform/pgtest"
)

func TestNativeOwnersMultiline(t *testing.T) {
	for owner, seed := range map[string]string{
		"blog":             "INSERT INTO commerce.content_entries(id,kind,status) VALUES(7,'blog','publish')",
		"company":          "INSERT INTO commerce.company_records(id,name) VALUES(7,'Books')",
		"company_location": "INSERT INTO commerce.company_records(id,name) VALUES(8,'Books');INSERT INTO commerce.company_records(id,parent_id,name) VALUES(7,8,'North')",
		"draft_order":      "INSERT INTO commerce.orders(id,order_state) VALUES(7,'checkout-draft')",
		"shop":             "",
		"location":         "INSERT INTO commerce.stock_locations(location_id,rank) VALUES(7,7)",
		"transfer":         "INSERT INTO commerce.stock_documents(id,kind) VALUES(7,'transfer')",
		"market":           `INSERT INTO public.store_markets(markets) VALUES('[{"id":"north-us"},{"id":"uk"}]') ON CONFLICT(singleton) DO UPDATE SET markets=excluded.markets`,
		"product":          "INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(7,'Mug','mug','simple','active')",
		"variant":          "INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(8,'Mug','mug','variable','active');INSERT INTO commerce.product_variants(id,product_id) VALUES(7,8)",
		"page":             "INSERT INTO commerce.content_entries(id,kind,status) VALUES(7,'page','draft')",
		"article":          "INSERT INTO commerce.content_entries(id,kind,status) VALUES(7,'article','draft')",
		"collection":       "INSERT INTO commerce.collections(id,mode) VALUES(7,'manual')",
		"file":             "INSERT INTO commerce.media_files(id) VALUES(7)",
		"customer":         "INSERT INTO commerce.customers(id) VALUES(7)",
		"order":            "INSERT INTO commerce.orders(id) VALUES(7)",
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
			if owner == "market" {
				id = "north-us"
			}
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
			if owner == "customer" || owner == "market" {
				token = fmt.Sprintf(`,"edit_token":%q`, get().EditToken)
			}
			patch := fmt.Sprintf(`{"idempotency_key":"patch","expected_schema_revision":"1","owner_type":%q,"owner_id":%q,"expected_revision":"0"%s,"operations":[{"op":"set","namespace":"custom","key":"note","value":"one\ntwo"}]}`, owner, id, token)
			if err := w.write(ctx, store, "metafields/patch", []byte(patch), &CDMetafieldsGetResult{}); err != nil {
				t.Fatal(err)
			}
			if doc := get(); string(doc.Values["custom"]["note"]) != `"one\ntwo"` {
				t.Fatal(doc)
			}
			if owner == "market" {
				if _, err := db.Exec(ctx, `UPDATE public.store_markets SET version=version+1,markets='[{"id":"uk"},{"id":"north-us","name":"North"}]'`); err != nil {
					t.Fatal(err)
				}
				if get().Revision != "1" {
					t.Fatal("rename lost market field")
				}
				if _, err := db.Exec(ctx, `UPDATE public.store_markets SET version=version+1,markets='[{"id":"uk"}]';UPDATE public.store_markets SET version=version+1,markets='[{"id":"north-us"}]'`); err != nil {
					t.Fatal(err)
				}
				if doc := get(); doc.Revision != "0" || len(doc.Values) != 0 {
					t.Fatal("reused market leaked values")
				}
				if err := w.write(ctx, store, "metafields/patch", []byte(strings.Replace(patch, "patch", "stale", 1)), &CDMetafieldsGetResult{}); !errors.Is(err, ErrEditConflict) {
					t.Fatalf("stale write: %v", err)
				}
			}
			if remove := map[string]string{"collection": "DELETE FROM commerce.collections WHERE id=7", "file": "DELETE FROM commerce.media_files WHERE id=7", "location": "DELETE FROM commerce.stock_locations WHERE location_id=7", "transfer": "DELETE FROM commerce.stock_documents WHERE id=7"}[owner]; remove != "" {
				if _, err := db.Exec(ctx, remove); err != nil {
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
