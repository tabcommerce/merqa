package orders

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// HistoricalOrder carries the original source facts. No cart, inventory or payment operation
// participates in this write. A target ID comes only from the caller's locked object receipt.
type HistoricalOrder struct {
	Shopify     bool                 `json:"-"`
	Number      string               `json:"number"`
	CustomerID  *int64               `json:"customer_id"`
	State       string               `json:"order_state"`
	Funds       string               `json:"funds_state"`
	Currency    string               `json:"currency"`
	Decimals    int                  `json:"price_decimals"`
	Billing     json.RawMessage      `json:"billing_address"`
	Shipping    json.RawMessage      `json:"shipping_address"`
	Subtotal    string               `json:"subtotal_amount"`
	Discount    string               `json:"discount_total"`
	DiscountTax string               `json:"discount_tax"`
	Freight     string               `json:"shipping_total"`
	FreightTax  string               `json:"shipping_tax"`
	Tax         string               `json:"tax_total"`
	Total       string               `json:"total_amount"`
	Refunded    string               `json:"refunded_total"`
	Created     time.Time            `json:"created_at"`
	Completed   *time.Time           `json:"completed_at"`
	Refunds     []HistoricalRefund   `json:"-"`
	Lines       []HistoricalLine     `json:"-"`
	Deliveries  []HistoricalDelivery `json:"-"`
	Coupons     []HistoricalCoupon   `json:"-"`
}

type HistoricalRefund struct {
	Amount  string    `json:"amount"`
	Created time.Time `json:"created_at"`
}

type HistoricalLine struct {
	Virtual     bool   `json:"virtual"`
	ProductID   *int64 `json:"product_id"`
	VariantID   *int64 `json:"variant_id"`
	Title       string `json:"title"`
	Quantity    int64  `json:"quantity"`
	Position    int    `json:"position"`
	UnitPrice   string `json:"unit_price"`
	Subtotal    string `json:"subtotal_net"`
	Net         string `json:"total_net"`
	SubtotalTax string `json:"subtotal_tax"`
	Tax         string `json:"total_tax"`
}
type HistoricalDelivery struct {
	Title    string `json:"method_title"`
	Position int    `json:"position"`
	Amount   string `json:"amount"`
	Tax      string `json:"tax"`
}
type HistoricalCoupon struct {
	Code   string `json:"code"`
	Amount string `json:"amount"`
	Tax    string `json:"tax"`
}

func ImportHistoricalOrder(ctx context.Context, tx pgx.Tx, target int64, in HistoricalOrder) (int64, error) {
	if in.Number == "" || in.Created.IsZero() || len(in.Currency) != 3 || target < 0 {
		return 0, errors.New("invalid historical order")
	}
	source := "woo_import"
	if in.Shopify {
		source = "shopify_import"
	}
	header, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	q := sqlc.New(tx)
	id, err := q.ImportHistoricalOrder(ctx, sqlc.ImportHistoricalOrderParams{ImportSource: source, Header: header, TargetID: target})
	if err != nil {
		return 0, err
	}
	if target != 0 {
		if err = q.AdminDeleteOrderLines(ctx, id); err != nil {
			return 0, err
		}
		if err = q.AdminDeleteOrderShippingLines(ctx, id); err != nil {
			return 0, err
		}
		if err = q.ClearHistoricalCoupons(ctx, id); err != nil {
			return 0, err
		}
	}
	if target != 0 {
		if err := q.ClearHistoricalRefunds(ctx, sqlc.ClearHistoricalRefundsParams{OrderID: id, ImportSource: source}); err != nil {
			return 0, err
		}
	}
	if len(in.Refunds) > 0 {
		raw, err := json.Marshal(in.Refunds)
		if err != nil {
			return 0, err
		}
		if err = q.ImportHistoricalRefunds(ctx, sqlc.ImportHistoricalRefundsParams{ImportSource: source, OrderID: id, Refunds: raw}); err != nil {
			return 0, err
		}
	}
	if len(in.Lines) > 0 {
		rows, err := json.Marshal(in.Lines)
		if err != nil {
			return 0, err
		}
		if _, err = q.AdminInsertOrderLines(ctx, sqlc.AdminInsertOrderLinesParams{OrderID: id, Lines: rows}); err != nil {
			return 0, err
		}
	}
	if len(in.Deliveries) > 0 {
		rows, err := json.Marshal(in.Deliveries)
		if err != nil {
			return 0, err
		}
		if err = q.AdminInsertOrderShippingLines(ctx, sqlc.AdminInsertOrderShippingLinesParams{OrderID: id, Lines: rows}); err != nil {
			return 0, err
		}
	}
	if len(in.Coupons) > 0 {
		rows, err := json.Marshal(in.Coupons)
		if err != nil {
			return 0, err
		}
		if err = q.ImportHistoricalCoupons(ctx, sqlc.ImportHistoricalCouponsParams{OrderID: id, Coupons: rows}); err != nil {
			return 0, err
		}
	}
	return id, nil
}
