package stages

import (
	"encoding/json"
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestImportProductPreservesPublicationAndOpeningStock(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	sample := json.RawMessage(`{"title":"Private","slug":"private","type":"simple","post_status":"publish","path":null,"regular_price":"10.99","manage_stock":"yes","stock":4,"stock_status":"instock","backorders":"no"}`)
	id, err := WriteProduct(ctx, tx, store, 0, sample)
	if err != nil {
		t.Fatal(err)
	}
	var matches bool
	if err = tx.QueryRow(ctx, `SELECT NOT online_store AND regular_price=10.99 AND (SELECT sum(quantity) FROM commerce.stock_balances WHERE owner_id=p.id)=4 FROM commerce.products p WHERE id=$1`, id).Scan(&matches); err != nil || !matches {
		t.Fatal(matches, err)
	}
}
