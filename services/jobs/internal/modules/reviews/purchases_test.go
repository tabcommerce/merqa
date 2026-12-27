package reviews

import (
	"testing"
	"time"

	"tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/pgtest"
)

func TestNativeInvitationOrdersRespectStoreAndRefunds(t *testing.T) {
	db := pgtest.PristinePool(t)
	store := pgtest.Store(t, db)

	now := time.Now().UTC().Truncate(time.Second)
	{
		for _, q := range []string{
			`INSERT INTO commerce.orders(id,number,order_key,order_state,billing_address,completed_at) VALUES (8, 'N8', 'secret', 'completed', '{"email":"buyer@example.test"}', $1)`,
			`INSERT INTO commerce.products(id,title,slug,product_kind,status,online_store,created_at) VALUES (3, 'Cup', 'cup', 'simple', 'active', true, $1)`,
			`INSERT INTO commerce.order_lines(order_id,id,product_id,title,quantity) SELECT 8, 1, 3, 'Cup', 2 WHERE $1::timestamptz IS NOT NULL`,
			`WITH r AS (INSERT INTO commerce.order_refunds(order_id,created_at) VALUES(8,$1) RETURNING id)
             INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax) SELECT 8,id,1,1,0,0 FROM r`,
		} {
			if _, err := db.Exec(t.Context(), q, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	s := Service{DB: db}
	orders, err := s.purchases(t.Context(), store, now.Unix()-10, now.Unix(), 1)
	if err != nil || len(orders) != 1 || len(orders[0].Items) != 1 || orders[0].Items[0].Quantity != 1 || !reviews.Reviewable(orders[0]) {
		t.Fatalf("native orders=%d err=%v", len(orders), err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.review_records(source_id,product_id,parent_id,purchase_binding,rating,author,body) VALUES ($1, 3, NULL, $2, 5, 'buyer', 'nice')`, store, orders[0].Binding); err != nil {
		t.Fatal(err)
	}
	orders, err = s.purchases(t.Context(), store, now.Unix()-10, now.Unix(), 1)
	if err != nil || len(orders) != 1 || reviews.Reviewable(orders[0]) {
		t.Fatalf("reviewed purchase eligible: %v", err)
	}
}
