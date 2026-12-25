package postgres_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/platform/pgtest"
)

// The lookups catalog pages, product writes and the order list repeat once per
// row must each have an index the planner can use for that predicate. With
// sequential scans priced out, a plan that still scans the table has none.
func TestRepeatedLookupsHaveAnIndex(t *testing.T) {
	db := pgtest.DB(t)
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, `SET LOCAL enable_seqscan=off`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ index, query string }{
		{"product_variants_product", `SELECT id FROM commerce.product_variants WHERE product_id=1 ORDER BY position,id`},
		{"product_options_name", `SELECT id FROM commerce.product_options WHERE product_id=1 AND lower(name)='size'`},
		{"collection_products_product", `SELECT collection_id FROM commerce.collection_products WHERE product_id=1`},
		{"product_tag_links_tag", `SELECT product_id FROM commerce.product_tag_links WHERE tag_id=1`},
		{"product_brand_links_brand", `SELECT product_id FROM commerce.product_brand_links WHERE brand_id=1`},
		{"stock_holds_owner", `SELECT quantity FROM commerce.stock_holds WHERE owner_id=1`},
		{"products_sku", `SELECT id FROM commerce.products WHERE lower(sku)=ANY('{a,b}'::text[])`},
		{"product_variants_sku", `SELECT id FROM commerce.product_variants WHERE lower(sku)=ANY('{a,b}'::text[])`},
		{"order_lines_order", `SELECT id FROM commerce.order_lines WHERE order_id=1`},
		{"order_lines_product", `SELECT id FROM commerce.order_lines WHERE product_id=1`},
		{"order_fulfillments_order", `SELECT id FROM commerce.order_fulfillments WHERE order_id=1`},
		{"order_shipping_lines_order", `SELECT id FROM commerce.order_shipping_lines WHERE order_id=1`},
		{"order_refunds_order", `SELECT id FROM commerce.order_refunds WHERE order_id=1`},
		{"order_returns_order", `SELECT id FROM commerce.order_returns WHERE order_id=1`},
		{"order_notes_order", `SELECT id FROM commerce.order_notes WHERE order_id=1`},
		{"order_discounts_order", `SELECT id FROM commerce.order_discounts WHERE order_id=1`},
		{"orders_customer", `SELECT id FROM commerce.orders WHERE customer_id=1 ORDER BY created_at DESC LIMIT 20`},
		{"customers_email", `SELECT id FROM commerce.customers c WHERE lower(btrim(c.email))='a@example.com'`},
	} {
		rows, err := tx.Query(ctx, `EXPLAIN (COSTS OFF) `+tc.query)
		if err != nil {
			t.Fatal(tc.index, err)
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(tc.index, err)
		}
		if plan := strings.Join(lines, "\n"); !strings.Contains(plan, tc.index) {
			t.Errorf("%s is not used:\n%s", tc.index, plan)
		}
	}
}
