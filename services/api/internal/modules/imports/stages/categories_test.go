package stages

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
)

func TestCategoryHierarchyBecomesCollections(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	source := uuid.New()
	terms := []json.RawMessage{
		[]byte(`{"id":"70","term_id":"10","parent":"20","slug":"chairs","name":"Oak","taxonomy":"product_cat","path":"/cat/chairs/oak/"}`),
		[]byte(`{"id":80,"term_id":20,"parent":0,"slug":"chairs","name":"Chairs","taxonomy":"product_cat","path":"/cat/chairs/"}`),
	}
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var product int64
	if err = tx.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,status,product_kind) VALUES('Oak','oak','active','simple') RETURNING id`).Scan(&product); err != nil {
		t.Fatal(err)
	}
	rows, err := WriteCategories(ctx, tx, store, source, terms, map[int64][]int64{70: {product}})
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, r := range rows {
		var slug, path string
		var member bool
		err = tx.QueryRow(ctx, `SELECT c.slug,r.original_path,EXISTS(SELECT FROM commerce.collection_products p WHERE p.collection_id=c.id AND p.product_id=$2) FROM commerce.collections c JOIN commerce.conversion_receipts r ON r.collection_id=c.id WHERE c.id=$1`, r.CollectionID, product).Scan(&slug, &path, &member)
		if err != nil || !member {
			t.Fatal(slug, path, member, err)
		}
		switch r.CategoryID {
		case 20:
			if slug != "chairs" || path != "/cat/chairs" {
				t.Fatal(slug, path)
			}
		case 10:
			if slug != "chairs-2" || path != "/cat/chairs/oak" {
				t.Fatal(slug, path)
			}
		default:
			t.Fatal(r)
		}
	}
	var renamed map[string]any
	if err = json.Unmarshal(terms[0], &renamed); err != nil {
		t.Fatal(err)
	}
	renamed["path"] = "/new/branch/"
	renamed["name"] = "Renamed"
	terms[0], err = json.Marshal(renamed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = WriteCategories(ctx, tx, store, source, terms, nil); err != nil {
		t.Fatal("rerun after source rename", err)
	}
	var updated bool
	if err = tx.QueryRow(ctx, `select exists(select from commerce.collections where title='Renamed') and not exists(select from commerce.storefront_redirects)`).Scan(&updated); err != nil || !updated {
		t.Fatal(updated, err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM commerce.conversion_receipts WHERE source_id=$1`, source).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}
