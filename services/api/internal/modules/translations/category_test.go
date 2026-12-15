package translations

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

// packages/contracts/catalog-collections.md §2.4.
func TestCategoryTranslationsBecomeCollectionTranslations(t *testing.T) {
	tx, store := fieldTx(t)
	ctx := t.Context()
	source := uuid.New()
	var collection int64
	if err := tx.QueryRow(ctx, `INSERT INTO commerce.collections(title,slug,mode) VALUES('Chairs','chairs','manual') RETURNING id`).Scan(&collection); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO commerce.conversion_receipts(source_id,category_id,collection_id,original_path) VALUES($1,11,$2,'/product-category/chairs/')`, source, collection); err != nil {
		t.Fatal(err)
	}
	// The French term of source category 11: its name, description and slug.
	for field, text := range map[string]string{"title": "Chaises", "description": "<p>Toutes les chaises</p>", "slug": "chaises"} {
		category := FieldTarget{StoreID: store, ObjectType: "product_cat", ObjectID: 11, Locale: "fr_FR", Field: field}
		target, err := CollectionField(ctx, tx, source, category)
		if err != nil || target.ObjectType != "merqa_collection" || target.ObjectID != collection || target.Locale != "fr_FR" || target.Field != field {
			t.Fatalf("%s: %+v %v", field, target, err)
		}
		original := SourceField{Text: "source " + field, FreeSlug: "chaises"}
		value := text
		if _, err = WriteField(ctx, tx, target, original, emptyEdit(t, tx, target, original, &value)); err != nil {
			t.Fatalf("%s: %v", field, err)
		}
		// The category is not a translatable object: nothing is ever stored under it.
		if _, err = WriteField(ctx, tx, category, original, FieldEdit{SourceDigest: sourceDigest(original.Text), Value: &value}); !errors.Is(err, ErrInvalidField) {
			t.Fatalf("%s written as a category translation: %v", field, err)
		}
	}
	var stored, categories int
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE object_type='merqa_collection' AND object_id=$1 AND locale='fr_FR'),
		count(*) FILTER (WHERE object_type='product_cat') FROM commerce.translation_fields WHERE true`, collection).Scan(&stored, &categories); err != nil {
		t.Fatal(err)
	}
	if stored != 3 || categories != 0 {
		t.Fatalf("%d collection fields, %d category fields", stored, categories)
	}
	// A category without a receipt, or of another source, has no destination.
	for _, tc := range []struct {
		source uuid.UUID
		id     int64
	}{{source, 12}, {uuid.New(), 11}} {
		k := FieldTarget{StoreID: store, ObjectType: "product_cat", ObjectID: tc.id, Locale: "fr_FR", Field: "title"}
		if _, err := CollectionField(ctx, tx, tc.source, k); !errors.Is(err, ErrCategoryUnmapped) {
			t.Errorf("source %s category %d: %v", tc.source, tc.id, err)
		}
	}
	// A field a collection does not translate is refused, not stored elsewhere.
	if _, err := CollectionField(ctx, tx, source, FieldTarget{StoreID: store, ObjectType: "product_cat", ObjectID: 11, Locale: "fr_FR", Field: "seo_title"}); !errors.Is(err, ErrInvalidField) {
		t.Errorf("unsupported field: %v", err)
	}
	// The table itself refuses the object type.
	nested, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = nested.Exec(ctx, `INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
		VALUES($1,'product_cat',11,'','fr_FR','title','Chaises',repeat('a',64),gen_random_uuid())`, source)
	var refused *pgconn.PgError
	if !errors.As(err, &refused) || refused.Code != "23514" {
		t.Fatalf("the table accepted a category translation: %v", err)
	}
	_ = nested.Rollback(ctx)
}

func TestCategoryTranslationsMapToCollections(t *testing.T) {
	tx, store := fieldTx(t)
	source := uuid.New()
	var collection int64
	if err := tx.QueryRow(t.Context(), "INSERT INTO commerce.collections(title,slug,mode) VALUES('Summer','summer','manual') RETURNING id").Scan(&collection); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "INSERT INTO commerce.conversion_receipts VALUES ($1,7,$2,'/category/summer/')", source, collection); err != nil {
		t.Fatal(err)
	}
	f := ImportField{ObjectID: 7, Locale: "fr_FR", Field: "title", Source: "Summer", Value: "Été"}
	unmapped := f
	unmapped.ObjectID = 8
	missing, err := NewWriter(tx).UpsertCategories(t.Context(), source, []ImportField{f, unmapped})
	if err != nil || len(missing) != 1 || missing[0] != 8 {
		t.Fatalf("missing %v: %v", missing, err)
	}
	k := FieldTarget{StoreID: store, ObjectType: "merqa_collection", ObjectID: collection, Locale: f.Locale, Field: f.Field}
	state, err := ReadField(t.Context(), tx, k, SourceField{Text: f.Source})
	if err != nil || state.Value == nil || *state.Value != f.Value {
		t.Fatalf("mapped %+v: %v", state, err)
	}
	if _, err = tx.Exec(t.Context(), "DELETE FROM commerce.collections WHERE id=$1", collection); err != nil {
		t.Fatal(err)
	}
	state, err = ReadField(t.Context(), tx, k, SourceField{Text: f.Source})
	if err != nil || state.Value != nil {
		t.Fatalf("orphaned %+v: %v", state, err)
	}
}
