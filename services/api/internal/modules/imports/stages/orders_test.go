package stages

import (
	"encoding/json"
	"fmt"
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestShopifyHistoricalOrderCurrencyPrecision(t *testing.T) {
	ctx := t.Context()
	tx, err := pgtest.Pool(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	for _, tc := range []struct {
		currency, total string
		decimals        int
	}{
		{"USD", "20.0", 2},
		{"JPY", "300.0", 0},
		{"KWD", "15", 3},
		{"USD", "12.345", 3},
	} {
		raw := json.RawMessage(fmt.Sprintf(`{"number":"S-%s-%s","created_at":"2026-01-01 00:00:00","status":"processing","funds":"paid","currency":"%s","total":"%s"}`, tc.currency, tc.total, tc.currency, tc.total))
		id, err := WriteShopifyOrder(ctx, tx, 0, 0, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		var decimals int
		if err := tx.QueryRow(ctx, `SELECT price_decimals FROM commerce.orders WHERE id=$1 AND total_amount=$2::numeric`, id, tc.total).Scan(&decimals); err != nil {
			t.Fatal(err)
		}
		if decimals != tc.decimals {
			t.Errorf("%s %s: got %d decimal places, want %d", tc.currency, tc.total, decimals, tc.decimals)
		}
	}
}

func TestHistoricalOrdersKeepOriginalAmounts(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	for i, currency := range []string{"USD", "EUR"} {
		raw := json.RawMessage(fmt.Sprintf(`{"number":"H-%d","created_at":"2018-09-11 08:04:00","completed_at":"2018-09-12 03:00:00","status":"wc-completed","currency":"%s","total":"24.83","items":[{"type":"line_item","name":"Chair","qty":"1","line_subtotal":"23","line_total":"20","line_tax":"1.83","line_subtotal_tax":"2.07"},{"type":"coupon","name":"Fall","discount_amount":"3","discount_amount_tax":"0.24"},{"type":"shipping","name":"Delivery","cost":"3","total_tax":"0"}],"refunds":[{"amount":"1.79"}]}`, i, currency))
		id, err := WriteOrder(ctx, tx, 0, 0, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		var match bool
		err = tx.QueryRow(ctx, `SELECT currency=$2 AND total_amount=24.83 AND subtotal_amount=23 AND tax_total=1.83 AND discount_total=3 AND discount_tax=0.24 AND refunded_total=1.79 AND shipping_total=3 AND created_at='2018-09-11T08:04:00Z' AND number=$3 FROM commerce.orders WHERE id=$1`, id, currency, fmt.Sprintf("H-%d", i)).Scan(&match)
		if err != nil || !match {
			t.Fatal(id, match, err)
		}
	}
	var extras int
	if err = tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM commerce.stock_movements)+(SELECT count(*) FROM commerce.payment_captures)+(SELECT count(*) FROM commerce.payment_refunds)`).Scan(&extras); err != nil || extras != 0 {
		t.Fatal(extras, err)
	}
}
