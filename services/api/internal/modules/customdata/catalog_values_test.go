package customdata

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

func TestCatalogFieldEditorsRoundTrip(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES (7,'Shirt','shirt','simple','active')`); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{Metaobjects: Metaobjects{DB: db, CursorRoot: "numbers-test", Usage: func(context.Context, pgx.Tx, int64, int64) error { return nil }}})
	actor := audit.Actor{StoreID: store}
	schema := "0"

	var types CDTypesResult
	if err := s.deps.Metaobjects.read(ctx, store, "types", nil, &types); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"product", "variant"} {
		if len(types.FieldDefinitions[owner].ValueTypes) < 50 {
			t.Fatalf("%s: %v", owner, types.FieldDefinitions[owner].ValueTypes)
		}
	}
	revision := "0"
	for i, tc := range []struct {
		typ, value, want string
		list             bool
	}{
		{"color", `["#fA0","#ffffff"]`, "#ffaa00", true},
		{"weight", `{"value":"2.50","unit":"kilograms"}`, "kilograms", false},
		{"date_time", `"2026-12-26T12:00:00+08:00"`, "04:00:00Z", false},
		{"multi_line_text_field", `"abc\ndef"`, "abc", false},
		{"json", `null`, "null", false},
		{"number_integer", `[7,"9223372036854775807"]`, "9223372036854775807", true},
	} {
		var field CDFieldsGetResult
		body := fmt.Sprintf(`{"idempotency_key":"f-%d","expected_schema_revision":%q,"owner_type":"product","namespace":"custom","key":%q,"name":%q,"value_type":%q,"is_list":%t,"public":true}`, i, schema, tc.typ, tc.typ, tc.typ, tc.list)
		if err := s.Write(ctx, actor, "fields/create", json.RawMessage(body), &field); err != nil {
			t.Fatalf("create %s: %v", tc.typ, err)
		}
		schema = field.SchemaRevision
		var got CDMetafieldsGetResult
		body = fmt.Sprintf(`{"owner_type":"product","owner_id":"7","idempotency_key":"p-%d","expected_revision":%q,"expected_schema_revision":%q,"operations":[{"op":"set","namespace":"custom","key":%q,"value":%s}]}`, i, revision, schema, tc.typ, tc.value)
		if err := s.Write(ctx, actor, "metafields/patch", json.RawMessage(body), &got); err != nil || !strings.Contains(string(got.Values["custom"][tc.typ]), tc.want) {
			t.Fatalf("patch %s: %s, %v", tc.typ, got.Values["custom"][tc.typ], err)
		}
		revision = got.Revision
	}
}
func TestCatalogFieldContractValues(t *testing.T) {
	raw, err := os.ReadFile("../../../../../packages/contracts/fixtures/custom-data-values.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Type         string
		List, Valid        bool
		Value, Validations json.RawMessage
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		if strings.HasSuffix(tc.Type, "_reference") || tc.Type == "id" || len(tc.Validations) > 0 && tc.Type != "rating" {
			continue
		}
		if got := nativeScalarType(tc.Type, tc.List) && validNativeScalar(tc.Type, tc.List, tc.Value); got != tc.Valid {
			t.Errorf("%s: valid=%v", tc.Name, got)
		}
	}
}
