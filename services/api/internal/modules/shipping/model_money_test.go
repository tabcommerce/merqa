package shipping

import (
	"encoding/json"
	"testing"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func TestCustomsUsesFulfillableUnits(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	pgtest.Store(t, db)
	_, err := db.Exec(ctx, `INSERT INTO commerce.orders(id) VALUES(1);
 INSERT INTO commerce.order_lines(order_id,id,quantity,total_net,total_tax) VALUES(1,1,1,10,1),(1,2,2,20,0);
 INSERT INTO commerce.order_refunds(order_id,id,ledger_refund_id,amount,tax_amount) VALUES(1,1,gen_random_uuid(),11,1);
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax) VALUES(1,1,1,1,10,1);
 WITH f AS (INSERT INTO commerce.order_fulfillments(order_id) VALUES(1) RETURNING id)
 INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,position,quantity) SELECT 1,id,2,1,1 FROM f`)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sqlc.New(db).LabelCustomsLines(ctx, sqlc.LabelCustomsLinesParams{OrderID: 1})
	var lines []struct {
		ID       int64 `json:"line_id"`
		Quantity int   `json:"quantity"`
	}
	if err != nil || json.Unmarshal(raw, &lines) != nil || len(lines) != 1 || lines[0].ID != 2 || lines[0].Quantity != 1 {
		t.Fatalf("%s %v", raw, err)
	}
}
