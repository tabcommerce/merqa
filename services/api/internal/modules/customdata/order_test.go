package customdata

import (
	"errors"
	"github.com/jackc/pgx/v5"
	"os"
	domain "tabcommerce.io/domain/customdata"
	"tabcommerce.io/platform/pgtest"
	"testing"
)

const orderCreate = `{"idempotency_key":"orderdef","expected_schema_revision":"0","owner_type":"order","namespace":"custom","key":"note","name":"Note","value_type":"single_line_text_field"}`
const orderPatch = `{"idempotency_key":"orderpatch","expected_schema_revision":"1","owner_type":"order","owner_id":"7","expected_revision":"0","operations":[{"op":"set","namespace":"custom","key":"note","value":"hello"}]}`

func TestOrderMetafields(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	w := Metaobjects{DB: db, Usage: domain.ApplyUsage, CursorRoot: "test"}
	var types CDTypesResult
	if err := w.read(ctx, store, "types", nil, &types); err != nil || len(types.FieldDefinitions["order"].ValueTypes) != 64 {
		t.Fatal("order capabilities", err)
	}
	if err := w.write(ctx, store, "fields/create", []byte(orderCreate), &CDFieldsGetResult{}); err != nil {
		t.Fatal(err)
	}
	var out CDMetafieldsGetResult
	if err := w.write(ctx, store, "metafields/patch", []byte(orderPatch), &out); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO commerce.orders(id) VALUES(7)"); err != nil {
		t.Fatal(err)
	}
	if err := w.write(ctx, store, "metafields/patch", []byte(orderPatch), &out); err != nil || out.Revision != "1" {
		t.Fatal(out, err)
	}
	if err := w.read(ctx, store, "metafields/get", map[string]string{"owner_type": "order", "owner_id": "7"}, &out); err != nil || string(out.Values["custom"]["note"]) != `"hello"` {
		t.Fatal(out, err)
	}
}
func TestOrderMetafieldsAreNeverPublic(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	w := Metaobjects{DB: db}
	ns := "custom"
	yes := true
	if err := w.createNativeField(t.Context(), store, CDFieldsCreateRequest{OwnerType: "order", Key: "note", Name: "Note", Namespace: &ns, Public: &yes, ValueType: "single_line_text_field", IdempotencyKey: "test"}); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read) VALUES('order','custom','note','Note','single_line_text_field',false,true)`); err == nil {
		t.Fatal("public order accepted")
	}
	if !privateFieldType("order_reference") {
		t.Fatal("order exposed as reference")
	}
}
func TestOrderMetafieldsErasedWithTheOrder(t *testing.T) {
	for _, stmt := range []string{"DELETE FROM commerce.orders", "UPDATE commerce.orders SET customer_id=NULL", "UPDATE commerce.orders SET billing_address='{}'", "DELETE FROM commerce.customers"} {
		t.Run(stmt, func(t *testing.T) {
			db := pgtest.IsolatedPool(t)
			store := pgtest.Store(t, db)
			ctx := t.Context()
			w := Metaobjects{DB: db, Usage: domain.ApplyUsage}
			if _, err := db.Exec(ctx, `INSERT INTO commerce.customers(id,email) VALUES(9,'me@example.org');INSERT INTO commerce.orders(id,customer_id,billing_address) VALUES(7,9,'{"email":"me@example.org"}')`); err != nil {
				t.Fatal(err)
			}
			if err := w.write(ctx, store, "fields/create", []byte(orderCreate), &CDFieldsGetResult{}); err != nil {
				t.Fatal(err)
			}
			patch := func() error {
				return w.write(ctx, store, "metafields/patch", []byte(orderPatch), &CDMetafieldsGetResult{})
			}
			if err := patch(); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, stmt); err != nil {
				t.Fatal(err)
			}
			var erased bool
			if err := db.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM commerce.native_metafield_documents) AND used_rows=0 AND used_bytes=0 AND EXISTS(SELECT FROM commerce.custom_data_commands WHERE idempotency_key='orderpatch' AND result_id=0 AND result_json IS NULL) FROM commerce.extension_usage`).Scan(&erased); err != nil || !erased {
				t.Fatal("order not erased", err)
			}
			if !errors.Is(patch(), ErrEditConflict) {
				t.Fatal("receipt replayed")
			}
		})
	}
}
func TestOrderOwnerMigrationRoundTrip(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx := t.Context()
	migration := func(dir string) error {
		sql, err := os.ReadFile("../../../../../db/migrations/000036_metafield_order_owner." + dir + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(ctx, string(sql))
		return err
	}
	if err := migration("down"); err != nil {
		t.Fatal(err)
	}
	if err := migration("up"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list) VALUES('order','custom','note','Note','single_line_text_field',false)`); err != nil {
		t.Fatal(err)
	}
	if migration("down") == nil {
		t.Fatal("unsafe downgrade")
	}
}

func TestValueEscapesPreservePairsAndLiteralBackslashes(t *testing.T) {
	for _, raw := range []string{`"\ud83d\ude00"`, `"\\ud800"`, `"�"`} {
		if !validValueEscapes([]byte(raw)) {
			t.Fatal(raw)
		}
	}
}

func TestCopyDraftFieldsToOrder(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	w := Metaobjects{DB: db, Usage: domain.ApplyUsage, CursorRoot: "test"}
	if _, err := db.Exec(ctx, "INSERT INTO commerce.orders(id,source,order_state) VALUES(7,'admin','checkout-draft')"); err != nil {
		t.Fatal(err)
	}
	if err := w.write(ctx, store, "fields/create", []byte(`{"idempotency_key":"matched","expected_schema_revision":"0","owner_type":"draft_order","namespace":"custom","key":"note","name":"Note","value_type":"multi_line_text_field","copy_to_order":true}`), &CDFieldsGetResult{}); err != nil {
		t.Fatal(err)
	}
	var doc CDMetafieldsGetResult
	if err := w.write(ctx, store, "metafields/patch", []byte(`{"idempotency_key":"draftpatch","expected_schema_revision":"2","owner_type":"draft_order","owner_id":"7","expected_revision":"0","operations":[{"op":"set","namespace":"custom","key":"note","value":"first\nsecond"}]}`), &doc); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE commerce.orders SET order_state='pending' WHERE id=7"); err != nil {
		t.Fatal(err)
	}
	var order CDMetafieldsGetResult
	if err := w.read(ctx, store, "metafields/get", map[string]string{"owner_type": "order", "owner_id": "7"}, &order); err != nil || string(order.Values["custom"]["note"]) != `"first\nsecond"` {
		t.Fatal(order, err)
	}
}
