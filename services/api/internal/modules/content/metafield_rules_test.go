package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/platform/pgtest"
)

func TestSupportedTypesAndOperators(t *testing.T) {
	type comparison struct{ op, hit, miss string }
	numbers := []comparison{{"eq", "10", "9"}, {"neq", "9", "10"}, {"gt", "9", "10"}, {"gte", "10", "11"}, {"lt", "11", "10"}, {"lte", "10", "9"}}
	for _, tc := range []struct {
		typ         string
		list        bool
		assignment  string
		comparisons []comparison
	}{
		{"single_line_text_field", false, `"Redwood"`, []comparison{{"eq", "Redwood", "redwood"}, {"neq", "redwood", "Redwood"}, {"starts_with", "Red", "wood"}, {"contains", "dwo", "DWO"}}},
		{"number_integer", false, `"10"`, numbers}, {"number_decimal", false, `"10.000000000000"`, numbers},
		{"boolean", false, `true`, []comparison{{"eq", "true", "false"}}},
		{"date", false, `"2024-02-29"`, []comparison{{"before", "2024-03-01", "2024-02-29"}, {"after", "2024-02-28", "2024-02-29"}}},
		{"single_line_text_field", true, `["Redwood","elm"]`, []comparison{{"contains", "elm", "wood"}}},
	} {
		t.Run(fmt.Sprintf("%s/list=%t", tc.typ, tc.list), func(t *testing.T) {
			f := newMetafieldFixture(t, tc.typ, tc.list, ProductFieldsChanged)
			if err := f.patch(t, "0", tc.assignment); err != nil {
				t.Fatal(err)
			}
			for _, c := range tc.comparisons {
				for _, check := range []struct {
					v     string
					count int
				}{{c.hit, 1}, {c.miss, 0}} {
					got, err := f.save(t, c.op, check.v)
					if err != nil || int(got.Count) != check.count {
						t.Fatalf("%s %q got %d want %d: %v", c.op, check.v, got.Count, check.count, err)
					}
				}
			}
			if _, err := f.save(t, "not_contains", "x"); err == nil {
				t.Fatal("unsupported comparison saved")
			}
		})
	}
}

type metafieldFixture struct {
	db      *pgxpool.Pool
	actor   audit.Actor
	content *Service
	writer  *customdata.Service
	field   string
}

func newMetafieldFixture(t *testing.T, typ string, list bool, hook customdata.ProductFieldHook) metafieldFixture {
	t.Helper()
	db := pgtest.PristinePool(t)
	actor := audit.Actor{StoreID: pgtest.Store(t, db)}
	f := metafieldFixture{db: db, actor: actor, content: New(Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: slog.New(slog.DiscardHandler)})}), writer: customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: db, ProductFieldsChanged: hook, Usage: func(context.Context, pgx.Tx, int64, int64) error { return nil }}})}
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES (9,'Mug','mug','simple','active')`); err != nil {
		t.Fatal(err)
	}
	var out customdata.CDFieldsGetResult
	body := fmt.Sprintf(`{"owner_type":"product","namespace":"extra","key":"label","name":"Label","value_type":%q,"is_list":%t,"idempotency_key":"create","expected_schema_revision":"0"}`, typ, list)
	if err := f.writer.Write(t.Context(), actor, "fields/create", []byte(body), &out); err != nil {
		t.Fatal(err)
	}
	f.field = out.ID
	return f
}
func (f metafieldFixture) save(t *testing.T, op, value string, others ...CollectionCondition) (ContentEntry, error) {
	t.Helper()
	conditions := append([]CollectionCondition{{Field: "metafield", MetafieldKey: "extra.label", Operator: op, Value: value}}, others...)
	return f.content.Save(t.Context(), f.actor, "collections", 0, "", uuid.NewString(), ContentInput{Title: "Group " + uuid.NewString(), Collection: &CollectionSettings{Mode: "automated", Rules: &CollectionRules{Match: "all", Conditions: conditions}}})
}
func (f metafieldFixture) patch(t *testing.T, revision, value string) error {
	t.Helper()
	body := fmt.Sprintf(`{"owner_type":"product","owner_id":"9","expected_revision":%q,"expected_schema_revision":"1","idempotency_key":%q,"operations":[{"op":"set","namespace":"extra","key":"label","value":%s}]}`, revision, uuid.NewString(), value)
	return f.writer.Write(t.Context(), f.actor, "metafields/patch", []byte(body), &customdata.CDMetafieldsGetResult{})
}

func TestMembershipRecomputedInSameTransaction(t *testing.T) {
	fail := false
	injected := errors.New("after membership recompute")
	var collection int64
	f := newMetafieldFixture(t, "single_line_text_field", false, func(ctx context.Context, tx pgx.Tx, store uuid.UUID, product int64, keys []string) error {
		if err := ProductFieldsChanged(ctx, tx, store, product, keys); err != nil {
			return err
		}
		var member bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM commerce.collection_products WHERE collection_id=$1 AND product_id=$2)`, collection, product).Scan(&member); err != nil {
			return err
		}
		if member == fail {
			t.Fatal("wrong in-transaction membership", member)
		}
		if fail {
			return injected
		}
		return nil
	})
	c, err := f.save(t, "eq", "Red")
	if err != nil {
		t.Fatal(err)
	}
	collection = c.ID
	if err = f.patch(t, "0", `"Red"`); err != nil {
		t.Fatal(err)
	}
	fail = true
	if err = f.patch(t, "1", `"Blue"`); !errors.Is(err, injected) {
		t.Fatal(err)
	}
	var kept bool
	if err = f.db.QueryRow(t.Context(), `SELECT d.values_json#>>'{extra,label}'='Red' AND d.revision=1 FROM commerce.native_metafield_documents d JOIN commerce.collection_products m ON m.product_id=d.owner_id WHERE m.collection_id=$1`, collection).Scan(&kept); err != nil || !kept {
		t.Fatalf("rollback: %v %v", kept, err)
	}
}

func TestDeletedDefinitionDisablesCondition(t *testing.T) {
	f := newMetafieldFixture(t, "single_line_text_field", false, ProductFieldsChanged)
	c, err := f.save(t, "eq", "red", CollectionCondition{Field: "title", Operator: "eq", Value: "Mug"})
	if err != nil || c.Count != 0 {
		t.Fatal(c, err)
	}
	if err = f.patch(t, "0", `"no match"`); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"id": f.field, "idempotency_key": "delete", "expected_revision": "1", "expected_schema_revision": "1"})
	if err := f.writer.Write(t.Context(), f.actor, "fields/delete", body, &customdata.CDFieldsDeleteResult{}); err != nil {
		t.Fatal(err)
	}
	c, err = f.content.Get(t.Context(), f.actor.StoreID, "collections", c.ID)
	if err != nil || c.Count != 1 || !c.Collection.Sources[0].Rules.Conditions[0].Disabled {
		t.Fatal(c, err)
	}
}

func TestAppMetafieldCannotDriveCollection(t *testing.T) {
	f := newMetafieldFixture(t, "single_line_text_field", false, nil)
	if _, err := f.db.Exec(t.Context(), `WITH token AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'demo',sha256('demo'),'{products.read}',now(),now()+interval '1 hour',now()) RETURNING id),
 app AS (INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,token_id,family_hash,refresh_hash)
 SELECT 'https://example.org/app','demo','{}',sha256('{}'),'app_demo','{products.read}',id,sha256('family'),sha256('refresh') FROM token RETURNING id)
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,external_app_id)
 SELECT 'product','app_demo','note','PrivateNote','single_line_text_field',false,id FROM app;
`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.save(t, "eq", "blue", CollectionCondition{Field: "metafield", MetafieldKey: "app_demo.note", Operator: "eq", Value: "blue"}); err == nil {
		t.Fatal("private condition accepted")
	}
}
