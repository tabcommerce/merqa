package products

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"tabcommerce.io/platform/pgtest"
)

func TestVariantMediaMembershipAndRaces(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `INSERT INTO commerce.media_files(id,name,mime_type,url) VALUES (20,'Hat','image/png','/hat'),(21,'Bag','image/png','/bag');
 INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(10,'Hat','hat','active','variable'),(11,'Bag','bag','active','variable');
 INSERT INTO commerce.product_media(product_id,media_id,position) VALUES(10,20,1)`); err != nil {
		t.Fatal(err)
	}
	foreignKey := func(err error) {
		t.Helper()
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || (pg.Code != "23503" && pg.Code != "23001") {
			t.Fatal("expected blocked association", err)
		}
	}
	_, err := db.Exec(ctx, `INSERT INTO commerce.product_variants(product_id,image_id) VALUES (11,20)`)
	foreignKey(err)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO commerce.product_media(product_id,media_id,position) VALUES (11,21,1)`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, e := db.Exec(ctx, `DELETE FROM commerce.media_files WHERE id=21`); done <- e }()
	select {
	case e := <-done:
		t.Fatal("did not wait for binder", e)
	case <-time.After(50 * time.Millisecond):
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	foreignKey(<-done)
}
