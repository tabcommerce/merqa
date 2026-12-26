package customdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"reflect"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestCustomerFieldVisibilityCAS(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	w := Metaobjects{DB: db, CursorRoot: "test-cursor-key"}

	var types CDTypesResult
	if err := w.read(ctx, store, "types", nil, &types); err != nil {
		t.Fatal(err)
	}
	capability := types.FieldDefinitions["customer"]
	if !reflect.DeepEqual(capability.ValueTypes, types.FieldDefinitions["order"].ValueTypes) ||
		!reflect.DeepEqual(capability.CreateFields, []string{"namespace", "key", "name", "value_type", "is_list", "target_definition_ids", "validations", "public"}) ||
		!reflect.DeepEqual(capability.UpdateFields, []string{"public"}) || capability.Deletable {
		t.Fatalf("unexpected customer definition capabilities: %+v", capability)
	}

	for _, invalid := range []struct{ owner, valueType, extra string }{
		{"shop", "single_line_text_field", `,"public":true`},
		{"customer", "product_reference", `,"public":true`},
		{"customer", "single_line_text_field", `,"is_list":true,"public":true`},
	} {
		body := fmt.Sprintf(`{"idempotency_key":"unsupported","expected_schema_revision":"0","owner_type":%q,"namespace":"custom","key":"status","name":"Status","value_type":%q%s}`, invalid.owner, invalid.valueType, invalid.extra)
		if err := w.write(ctx, store, "fields/create", json.RawMessage(body), &CDFieldsGetResult{}); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("unsupported field %s/%s%s: %v", invalid.owner, invalid.valueType, invalid.extra, err)
		}
	}
	var created CDFieldsGetResult
	create := json.RawMessage(`{"idempotency_key":"field","expected_schema_revision":"0","owner_type":"customer","namespace":"custom","key":"status","name":"Status","value_type":"single_line_text_field","public":true}`)
	if err := w.write(ctx, store, "fields/create", create, &created); err != nil || !created.Public || created.Revision != "1" || created.SchemaRevision != "1" {
		t.Fatalf("new visible field: %+v, %v", created, err)
	}
	update := func(key, schema, revision string) json.RawMessage {
		return json.RawMessage(`{"id":"` + created.ID + `","idempotency_key":"` + key + `","expected_schema_revision":"` + schema + `","expected_revision":"` + revision + `","public":false}`)
	}
	var hidden CDFieldsGetResult
	if err := w.write(ctx, store, "fields/update", update("hide", "1", "1"), &hidden); err != nil || hidden.Public || hidden.Revision != "2" || hidden.SchemaRevision != "2" {
		t.Fatalf("updated visibility: %+v, %v", hidden, err)
	}
	var got CDFieldsGetResult
	if err := w.write(ctx, store, "fields/update", update("wrong-schema", "1", "2"), &got); !errors.Is(err, ErrSchemaConflict) {
		t.Fatalf("stale schema accepted: %v", err)
	}
	if err := w.write(ctx, store, "fields/update", update("wrong-field", "2", "1"), &got); !errors.Is(err, ErrEditConflict) {
		t.Fatalf("stale field accepted: %v", err)
	}
	if err := w.write(ctx, store, "fields/create", create, &got); err != nil || !reflect.DeepEqual(got, created) {
		t.Fatalf("create replay returned changed field: %+v, %v", got, err)
	}
	if err := w.read(ctx, store, "fields/get", map[string]string{"id": created.ID}, &got); err != nil || !reflect.DeepEqual(got, hidden) {
		t.Fatalf("field GET did not return current visibility: %+v, %v", got, err)
	}
	var list CDFieldsListResult
	if err := w.read(ctx, store, "fields/list", listInput{First: 25, Owner: "customer"}, &list); err != nil || len(list.Nodes) != 1 || list.Nodes[0].Public || list.Nodes[0].Revision != "2" || list.Nodes[0].UpdatedAt != hidden.UpdatedAt || list.SchemaRevision != "2" {
		t.Fatalf("field list did not return current visibility: %+v, %v", list, err)
	}
}

func TestCustomerMetafieldsUseNativeCustomer(t *testing.T) {
	db := pgtest.Pool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	store := pgtest.Store(t, db)
	const ownerID = "9007199254740993" // Exact even above JavaScript's safe integer range.
	if _, err := db.Exec(ctx, `INSERT INTO commerce.customers(id) VALUES ($1)`, int64(9007199254740993)); err != nil {
		t.Fatal(err)
	}
	usageCalls := 0
	var usageBytes int64
	w := Metaobjects{DB: db, CursorRoot: "customer-fence-test", Usage: func(_ context.Context, _ pgx.Tx, _, bytes int64) error {
		usageCalls++
		usageBytes += bytes
		return nil
	}}
	s := New(Deps{Metaobjects: w})
	actor := audit.Actor{StoreID: store}
	create := json.RawMessage(`{"idempotency_key":"field","expected_schema_revision":"0","owner_type":"customer","namespace":"custom","key":"status","name":"Status","value_type":"single_line_text_field"}`)
	var field CDFieldsGetResult
	if err := s.Write(ctx, actor, "fields/create", create, &field); err != nil || field.Public {
		t.Fatalf("create private customer field: %+v %v", field, err)
	}
	read := func() (CDMetafieldsGetResult, error) {
		var out CDMetafieldsGetResult
		err := s.Read(ctx, store, "metafields/get", map[string]string{"owner_type": "customer", "owner_id": ownerID}, &out)
		return out, err
	}
	patch := func(key, revision, token, value string) (CDMetafieldsGetResult, error) {
		var out CDMetafieldsGetResult
		body := fmt.Sprintf(`{"owner_type":"customer","owner_id":%q,"idempotency_key":%q,"expected_revision":%q,"expected_schema_revision":"1","edit_token":%q,"operations":[{"op":"set","namespace":"custom","key":"status","value":%s}]}`, ownerID, key, revision, token, value)
		err := s.Write(ctx, actor, "metafields/patch", json.RawMessage(body), &out)
		return out, err
	}
	empty, err := read()
	if err != nil || empty.Revision != "0" || empty.OwnerID != ownerID || empty.EditToken == "" || len(empty.Values) != 0 {
		t.Fatalf("new customer document: %+v %v", empty, err)
	}
	const bronze = `"\u0062ronze"`
	first, err := patch("first", "0", empty.EditToken, bronze)
	if err != nil || first.ID == nil || first.Revision != "1" || first.SchemaRevision != "1" || first.OwnerID != ownerID || string(first.Values["custom"]["status"]) != `"bronze"` {
		t.Fatalf("first patch: %+v %v", first, err)
	}
	if want := int64(len(`{"custom":{"status":"bronze"}}`)); usageBytes != want {
		t.Fatalf("charged %d bytes for an escaped value; erasure can recover %d", usageBytes, want)
	}
	second, err := patch("second", "1", first.EditToken, `"silver"`)
	if err != nil || second.ID == nil || *second.ID != *first.ID || second.Revision != "2" || second.SchemaRevision != "1" {
		t.Fatalf("second patch: %+v %v", second, err)
	}
	if got, err := read(); err != nil || !reflect.DeepEqual(got, second) {
		t.Fatalf("GET did not return current PG values: %+v %v", got, err)
	}
	if got, err := patch("first", "0", empty.EditToken, bronze); err != nil || !reflect.DeepEqual(got, first) || usageCalls != 2 {
		t.Fatalf("fresh verification must allow original replay without charging again: %+v %v (usage %d)", got, err, usageCalls)
	}
	if _, err := db.Exec(ctx, `DELETE FROM commerce.customers WHERE id=$1`, int64(9007199254740993)); err != nil {
		t.Fatal(err)
	}
	if got, err := read(); !errors.Is(err, pgx.ErrNoRows) || got.ID != nil {
		t.Fatalf("missing customer: %+v %v", got, err)
	}
}
