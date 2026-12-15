package paymentledger

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	"tabcommerce.io/platform/payments"
)

// WindowTarget identifies the capture whose actual method and account policy
// the provider must verify. Do not use today's connection or a store setting.
type WindowTarget struct {
	payments.Attempt
	Payment, Order string
}

// ClosedWindows is a final provider decision, not an estimated future deadline.
type ClosedWindows struct {
	Target                          WindowTarget
	Method                          string
	RefundClosedAt, DisputeClosedAt time.Time
}

// ObserveCaptureWindows reads outside all PG transactions. There is no default
// authority: an unsupported adapter must leave the store winding down.
func ObserveCaptureWindows(ctx context.Context, db *pgxpool.Pool, store, receipt uuid.UUID, read func(context.Context, WindowTarget) (ClosedWindows, error)) error {
	if read == nil {
		return payments.ErrUnknown
	}
	q := ledgerdb.New(db)
	c, err := q.CaptureWindowTarget(ctx, receipt)
	if err != nil {
		return err
	}
	if c.Identity != store {
		return ErrRefundConflict
	}
	m := payments.Merchant{Store: c.Identity.String(), Provider: c.Provider, Mode: c.Mode, Account: c.Merchant, Generation: c.ConnectionGeneration, Source: c.Source}
	a := payments.Attempt{Merchant: m, Checkout: c.CheckoutID, Revision: c.QuoteRevision, Number: c.AttemptID, Amount: payments.Money{Currency: c.Currency, Minor: c.CapturedMinor}}
	target := WindowTarget{Attempt: a, Payment: c.PaymentReference, Order: c.ProviderOrder}
	w, err := read(ctx, target)
	if err != nil {
		return err
	}
	if w.Target != target || w.RefundClosedAt.IsZero() || w.DisputeClosedAt.IsZero() {
		return payments.ErrUnknown
	}
	n, err := q.RecordClosedCaptureWindows(ctx, ledgerdb.RecordClosedCaptureWindowsParams{
		ReceiptID: receipt, Epoch: c.Epoch, Revision: c.DisputeRevision, Method: w.Method,
		RefundAt: pgtype.Timestamptz{Time: w.RefundClosedAt, Valid: true}, DisputeAt: pgtype.Timestamptz{Time: w.DisputeClosedAt, Valid: true},
	})
	if err == nil && n != 1 {
		return payments.ErrUnknown
	}
	return err
}
