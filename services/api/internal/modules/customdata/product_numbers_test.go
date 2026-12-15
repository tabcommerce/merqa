package customdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

// An integer or decimal product field takes a JSON number as well as its decimal string, and stores the
// decimal string either way; the number's own text is what is validated, so it is never rounded through a
// float and an exponent, a fraction for an integer or an out-of-range value is refused as its string is.
func TestProductNumberFieldsTakeJSONNumbers(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES (7,'Shirt','shirt','simple','active')`); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{Metaobjects: Metaobjects{DB: db, CursorRoot: "numbers-test", Usage: func(context.Context, pgx.Tx, int64, int64) error { return nil }}})
	actor := audit.Actor{StoreID: store}
	schema := "0"
	for _, f := range []struct{ key, typ string }{{"weight_g", "number_integer"}, {"ratio", "number_decimal"}} {
		var field CDFieldsGetResult
		body := fmt.Sprintf(`{"idempotency_key":"f-%s","expected_schema_revision":%q,"owner_type":"product","namespace":"custom","key":%q,"name":%q,"value_type":%q}`, f.key, schema, f.key, f.key, f.typ)
		if err := s.Write(ctx, actor, "fields/create", json.RawMessage(body), &field); err != nil {
			t.Fatalf("create %s: %v", f.key, err)
		}
		schema = field.SchemaRevision
	}
	revision, n := "0", 0
	patch := func(key, value string) (CDMetafieldsGetResult, error) {
		n++
		var out CDMetafieldsGetResult
		body := fmt.Sprintf(`{"owner_type":"product","owner_id":"7","idempotency_key":"p-%d","expected_revision":%q,"expected_schema_revision":%q,"operations":[{"op":"set","namespace":"custom","key":%q,"value":%s}]}`, n, revision, schema, key, value)
		err := s.Write(ctx, actor, "metafields/patch", json.RawMessage(body), &out)
		if err == nil {
			revision = out.Revision
		}
		return out, err
	}
	for _, c := range []struct{ key, value, stored string }{
		{"weight_g", `180`, `"180"`},
		{"weight_g", `"181"`, `"181"`},
		{"weight_g", `-9223372036854775808`, `"-9223372036854775808"`},
		{"ratio", `2.5`, `"2.5"`},
		{"ratio", `12345678901234567890.123456789012`, `"12345678901234567890.123456789012"`},
		{"ratio", `"0.75"`, `"0.75"`},
	} {
		out, err := patch(c.key, c.value)
		if err != nil || string(out.Values["custom"][c.key]) != c.stored {
			t.Fatalf("%s = %s: stored %s, %v", c.key, c.value, out.Values["custom"][c.key], err)
		}
	}
	for _, c := range []struct{ key, value string }{
		{"weight_g", `180.0`}, {"weight_g", `1e3`}, {"weight_g", `9223372036854775808`}, {"weight_g", `true`}, {"weight_g", `"18 0"`},
		{"ratio", `1e-3`}, {"ratio", `0.1234567890123`}, {"ratio", `null`},
	} {
		if _, err := patch(c.key, c.value); !errors.Is(err, ErrInvalidEntry) {
			t.Fatalf("%s = %s was accepted: %v", c.key, c.value, err)
		}
	}
	var stored string
	if err := db.QueryRow(ctx, `SELECT values_json::text FROM commerce.native_metafield_documents WHERE owner_type='product' AND owner_id=7`).Scan(&stored); err != nil || stored != `{"custom": {"ratio": "0.75", "weight_g": "-9223372036854775808"}}` {
		t.Fatalf("stored document %s %v", stored, err)
	}
}
