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

func TestDigitalAssignmentsRoundTrip(t *testing.T) {
	ctx := t.Context()
	src, dst := pgtest.PristinePool(t), pgtest.PristinePool(t)
	id := pgtest.Store(t, src)
	pgtest.Store(t, dst)
	if _, err := src.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind)
 VALUES (1,'Book','book','active','variable');
 INSERT INTO commerce.product_variants(id,product_id) SELECT n,1 FROM generate_series(2,258) n;
 INSERT INTO commerce.digital_files(id,name,bytes,digest) SELECT gen_random_uuid(),n,4,repeat('0',64)
 FROM unnest(ARRAY['a.pdf','b.pdf']) n;
 INSERT INTO commerce.digital_product_offers(product_id,max_downloads) VALUES (1,3);
 INSERT INTO commerce.digital_product_files(product_id,position,file_id)
 SELECT 1,row_number() OVER (ORDER BY name DESC),id FROM commerce.digital_files;
 INSERT INTO commerce.digital_item_offers(sale_item_id,variant_id,override_files,lifetime_days)
 SELECT id,variant_id,true,7 FROM commerce.sale_items;
 INSERT INTO commerce.digital_item_files(sale_item_id,position,file_id)
 SELECT s.id,1,f.id FROM commerce.sale_items s CROSS JOIN commerce.digital_files f WHERE f.name='a.pdf'`); err != nil {
		t.Fatal(err)
	}
	var catalogs, native bytes.Buffer
	nc, err := writeCatalogs(ctx, sqlc.New(src), id, time.Time{}, &catalogs)
	if err != nil {
		t.Fatal(err)
	}
	n, err := writeNativeCommerce(ctx, sqlc.New(src), id, time.Time{}, &native)
	if err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, dst, func(tx pgx.Tx) error {
		q := exitrestore.New(tx)
		if err := restoreCatalogs(ctx, q, id, time.Time{}, &catalogs, nc); err != nil {
			return err
		}
		return restoreNativeCommerce(ctx, q, id, time.Time{}, bytes.NewReader(native.Bytes()), n)
	}); err != nil {
		t.Fatal(err)
	}
	var restored bytes.Buffer
	if count, err := writeNativeCommerce(ctx, sqlc.New(dst), id, time.Time{}, &restored); err != nil || count != n || !bytes.Equal(native.Bytes(), restored.Bytes()) {
		t.Fatalf("assignment facts changed across restore: %d of %d, %v", count, n, err)
	}
	var intact bool
	if err := dst.QueryRow(ctx, `SELECT count(*)=257 AND bool_and(d.lifetime_days=7 AND cardinality(d.files)=1 AND d.files[1]=f.id)
 FROM commerce.digital_delivery d CROSS JOIN commerce.digital_files f WHERE f.name='a.pdf'`).Scan(&intact); err != nil || !intact {
		t.Fatalf("lost sale item overrides across pages: %v", err)
	}
}
