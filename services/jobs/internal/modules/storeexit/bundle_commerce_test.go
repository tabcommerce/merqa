package storeexit

import (
	"bytes"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func TestAutomaticCollectionMembershipConsistentAfterRestore(t *testing.T) {
	ctx := t.Context()
	source := pgtest.PristinePool(t)
	dest := pgtest.PristinePool(t)
	store := pgtest.Store(t, source)
	if _, err := dest.Exec(ctx, `INSERT INTO store_identity(store_id) VALUES($1)`, store); err != nil {
		t.Fatal(err)
	}
	_, err := source.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(9,'Mug','mug','simple','active'),(10,'Cup','cup','simple','active');
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list) VALUES('product','extra','tag','Tag','single_line_text_field',false);
 INSERT INTO commerce.collections(id,title,slug,mode,sources) VALUES(7,'Red','red','automated','[{"rules":{"match":"all","conditions":[{"field":"metafield","metafield_key":"extra.tag","operator":"eq","value":"red"}]}}]');
 INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json) SELECT store_id,'product',9,'{"extra":{"tag":"red"}}' FROM store_identity;
 SELECT * FROM commerce.recompute_collection_members(ARRAY[7]::bigint[],0,(SELECT store_id FROM store_identity))`)
	if err != nil {
		t.Fatal(err)
	}
	var native, custom bytes.Buffer
	cutoff := time.Now().UTC().Add(time.Minute)
	n, err := writeNativeCommerce(ctx, sqlc.New(source), store, cutoff, &native)
	if err != nil {
		t.Fatal(err)
	}
	m, err := writeCustomData(ctx, sqlc.New(source), store, cutoff, &custom)
	if err != nil {
		t.Fatal(err)
	}
	if err = pgx.BeginFunc(ctx, dest, func(tx pgx.Tx) error {
		q := exitrestore.New(tx)
		if err := restoreNativeCommerce(ctx, q, store, cutoff, &native, n); err != nil {
			return err
		}
		return restoreCustomData(ctx, q, store, cutoff, &custom, m)
	}); err != nil {
		t.Fatal(err)
	}
	var member int64
	if err = dest.QueryRow(ctx, `SELECT product_id FROM commerce.collection_products WHERE collection_id=7 AND NOT manual ORDER BY position,product_id LIMIT 1`).Scan(&member); err != nil || member != 9 {
		t.Fatal(member, err)
	}
	var changes int
	if err = dest.QueryRow(ctx, `SELECT count(*) FROM commerce.recompute_collection_members(ARRAY[7]::bigint[],0,(SELECT store_id FROM store_identity))`).Scan(&changes); err != nil || changes != 0 {
		t.Fatal(changes, err)
	}
}
