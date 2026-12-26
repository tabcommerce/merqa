package customdata

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"tabcommerce.io/platform/pgtest"
)

// Product and variant fields can be opened to the online store at creation and later, which is
// what lets themes render them; shop, page and article fields stay admin-only.
func TestProductAndVariantFieldsOpenToTheOnlineStore(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	w := Metaobjects{DB: db, CursorRoot: "test-cursor-key"}

	var types CDTypesResult
	if err := w.read(ctx, store, "types", nil, &types); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"product", "variant"} {
		c := types.FieldDefinitions[owner]
		if !reflect.DeepEqual(c.CreateFields, []string{"namespace", "key", "name", "value_type", "is_list", "target_definition_ids", "validations", "public", "filterable", "position"}) || !reflect.DeepEqual(c.UpdateFields, []string{"public", "filterable", "position"}) {
			t.Fatalf("%s capabilities do not offer online store access: %+v", owner, c)
		}
	}
	for _, owner := range []string{"shop", "page", "article"} {
		if c := types.FieldDefinitions[owner]; len(c.UpdateFields) != 0 || reflect.DeepEqual(c.CreateFields[len(c.CreateFields)-1], "public") {
			t.Fatalf("%s fields must stay admin-only: %+v", owner, c)
		}
		body := `{"idempotency_key":"closed-` + owner + `","expected_schema_revision":"0","owner_type":"` + owner + `","namespace":"custom","key":"note","name":"Note","value_type":"single_line_text_field","public":true}`
		if err := w.write(ctx, store, "fields/create", json.RawMessage(body), &CDFieldsGetResult{}); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("a public %s field was accepted: %v", owner, err)
		}
	}

	var material CDFieldsGetResult
	create := `{"idempotency_key":"material","expected_schema_revision":"0","owner_type":"product","namespace":"custom","key":"material","name":"Material","value_type":"single_line_text_field","public":true,"filterable":true,"position":5}`
	if err := w.write(ctx, store, "fields/create", json.RawMessage(create), &material); err != nil || !material.Public || !material.Filterable || material.Position == nil || *material.Position != 5 {
		t.Fatalf("public product field: %+v, %v", material, err)
	}
	var fit CDFieldsGetResult
	create = `{"idempotency_key":"fit","expected_schema_revision":"` + material.SchemaRevision + `","owner_type":"variant","namespace":"custom","key":"fit","name":"Fit","value_type":"single_line_text_field"}`
	if err := w.write(ctx, store, "fields/create", json.RawMessage(create), &fit); err != nil || fit.Public {
		t.Fatalf("private variant field: %+v, %v", fit, err)
	}
	var opened CDFieldsGetResult
	update := `{"id":"` + fit.ID + `","idempotency_key":"open-fit","expected_schema_revision":"` + fit.SchemaRevision + `","expected_revision":"1","public":true,"filterable":true,"position":8}`
	if err := w.write(ctx, store, "fields/update", json.RawMessage(update), &opened); err != nil || !opened.Public || !opened.Filterable || opened.Position == nil || *opened.Position != 8 || opened.Revision != "2" {
		t.Fatalf("opening the variant field: %+v, %v", opened, err)
	}
	onlyPos := `{"id":"` + fit.ID + `","idempotency_key":"position-only","expected_schema_revision":"` + opened.SchemaRevision + `","expected_revision":"2","position":0}`
	if err := w.write(ctx, store, "fields/update", json.RawMessage(onlyPos), &opened); err != nil || opened.Position == nil || *opened.Position != 0 || !opened.Filterable || !opened.Public {
		t.Fatal(opened, err)
	}
	var stored bool
	if err := db.QueryRow(ctx, `SELECT public_read FROM commerce.native_field_definitions WHERE owner_type = 'variant' AND key = 'fit'`).Scan(&stored); err != nil || !stored {
		t.Fatalf("the definition is not open in the database: %v %v", stored, err)
	}
	rename := `{"id":"` + material.ID + `","idempotency_key":"rename","expected_schema_revision":"` + opened.SchemaRevision + `","expected_revision":"1","name":"Fabric","public":false}`
	if err := w.write(ctx, store, "fields/update", json.RawMessage(rename), &CDFieldsGetResult{}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unexpected native field rename: %v", err)
	}
	hide := `{"id":"` + fit.ID + `","idempotency_key":"hide-fit","expected_schema_revision":"` + opened.SchemaRevision + `","expected_revision":"3","public":false}`
	if err := w.write(ctx, store, "fields/update", json.RawMessage(hide), &opened); err != nil || opened.Public || opened.Filterable {
		t.Fatal(opened, err)
	}
}

// Storefront pages show product and variant fields, so writing them purges the shop's CDN like any
// catalog write; customer fields never reach a cached page and purge nothing.
func TestCatalogFieldWritesPurgeTheCDN(t *testing.T) {
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	customer := int64(0)
	if err := db.QueryRow(ctx, `INSERT INTO commerce.customers(email) VALUES ('ann@example.com') RETURNING id`).Scan(&customer); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.native_field_definitions(owner_type, namespace, key, name, value_type, is_list) VALUES ('customer', 'custom', 'nickname', 'Nickname', 'single_line_text_field', false)`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		stmt  string
		purge bool
	}{
		{`INSERT INTO commerce.native_metafield_documents(source_id, owner_type, owner_id, values_json) VALUES ($1, 'customer', ` + itoa(customer) + `, '{"custom":{"nickname":"Ann"}}')`, false},
		{`UPDATE commerce.native_field_definitions SET public_read = true WHERE owner_type = 'customer'`, false},
		{`INSERT INTO commerce.native_field_definitions(owner_type, namespace, key, name, value_type, is_list) VALUES ('variant', 'custom', 'fit', 'Fit', 'single_line_text_field', false)`, true},
		{`UPDATE commerce.native_field_definitions SET public_read = true WHERE owner_type = 'variant'`, true},
		{`INSERT INTO commerce.native_metafield_documents(source_id, owner_type, owner_id, values_json) VALUES ($1, 'product', 7, '{"custom":{"material":"wool"}}')`, true},
		{`UPDATE commerce.native_metafield_documents SET values_json = '{"custom":{"material":"silk"}}', revision = revision + 1 WHERE owner_type = 'product'`, true},
		{`DELETE FROM commerce.native_metafield_documents WHERE owner_type = 'product'`, true},
		{`DELETE FROM commerce.native_field_definitions WHERE owner_type = 'variant'`, true},
	} {
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, "SET LOCAL merqa.cdn_purge='on'"); err != nil {
			t.Fatal(err)
		}
		var args []any
		if strings.Contains(c.stmt, "$1") {
			args = append(args, store)
		}
		if _, err = tx.Exec(ctx, c.stmt, args...); err != nil {
			t.Fatalf("%s: %v", c.stmt, err)
		}
		var staged int
		if err = tx.QueryRow(ctx, "SELECT count(*) FROM commerce.cdn_purge_outbox WHERE status = 'pending'").Scan(&staged); err != nil {
			t.Fatal(err)
		}
		if staged > 0 != c.purge {
			t.Fatalf("%s staged %d purges, want purge=%t", c.stmt, staged, c.purge)
		}
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(ctx, "DELETE FROM commerce.cdn_purge_outbox"); err != nil {
			t.Fatal(err)
		}
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestProductReferenceListRoundTrip(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,product_kind,status) SELECT i,'Item '||i,'item-'||i,'simple','active' FROM generate_series(1,3)i`); err != nil {
		t.Fatal(err)
	}
	w := Metaobjects{DB: db, CursorRoot: "test-cursor-key", Usage: func(context.Context, pgx.Tx, int64, int64) error { return nil }}
	var field CDFieldsGetResult
	if err := w.write(ctx, store, "fields/create", json.RawMessage(`{"owner_type":"product","namespace":"custom","key":"related","value_type":"product_reference","is_list":true,"name":"Related","expected_schema_revision":"0","idempotency_key":"ref-field"}`), &field); err != nil {
		t.Fatal(err)
	}
	const refs = `[{"kind":"product","id":"3"},{"kind":"product","id":"2"}]`
	body := `{"owner_type":"product","owner_id":"1","expected_revision":"0","expected_schema_revision":"` + field.SchemaRevision + `","idempotency_key":"save-ref","operations":[{"op":"set","namespace":"custom","key":"related","value":` + refs + `}]}`
	var saved, got CDMetafieldsGetResult
	if err := w.write(ctx, store, "metafields/patch", json.RawMessage(body), &saved); err != nil {
		t.Fatal(err)
	}
	if err := w.read(ctx, store, "metafields/get", map[string]string{"owner_type": "product", "owner_id": "1"}, &got); err != nil {
		t.Fatal(err)
	}
	for _, doc := range []CDMetafieldsGetResult{saved, got} {
		var v []map[string]string
		if err := json.Unmarshal(doc.Values["custom"]["related"], &v); err != nil || !reflect.DeepEqual(v, []map[string]string{{"kind": "product", "id": "3"}, {"kind": "product", "id": "2"}}) {
			t.Fatal(v, err)
		}
	}
}
