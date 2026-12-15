package paymentledger

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	"tabcommerce.io/platform/payments"
)

// ProviderNotice contains only references supplied by a verified provider event.
// It cannot select a store, command, outcome, balance or credential generation.
// Deauthorized says the provider reported the account leaving the platform
// application; only a provider read can confirm that.
type ProviderNotice struct {
	Provider, Mode, Account, Payment, Refund, Dispute string
	Deauthorized                                      bool
}

func RequeryNotifiedRefund(ctx context.Context, db *pgxpool.Pool, n ProviderNotice, resolve RefundResolver) error {
	q := ledgerdb.New(db)
	row, err := q.NotifiedRefund(ctx, ledgerdb.NotifiedRefundParams{Provider: n.Provider, Mode: n.Mode, Merchant: n.Account, Payment: n.Payment, Refund: n.Refund})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	id := ledgerdb.RefundDispatchParams{ReceiptID: row.ReceiptID, CommandID: row.CommandID}
	r, err := q.RefundDispatch(ctx, id)
	if err != nil || r.State != "pending" {
		return err
	}
	a, c := originalRefund(id.CommandID, r)
	client, err := resolve(ctx, a.Merchant)
	if err != nil {
		return err
	}
	// If the write response was lost, use the original command's provider
	// recovery lookup. Never substitute a callback's refund ID for that proof.
	return readRefund(ctx, db, r.Identity, id, client, a, c, r.RefundReference)
}

// RequeryNotifiedDisputes reads outside PG, then fences the result against any
// intervening complete observation, even a confirmation of the same decisions.
func RequeryNotifiedDisputes(ctx context.Context, db *pgxpool.Pool, n ProviderNotice, read func(context.Context, payments.Attempt, string) (map[string]payments.DisputeState, error)) error {
	if n.Provider != "stripe" || n.Dispute == "" || n.Refund != "" {
		return payments.ErrInvalid
	}
	q := ledgerdb.New(db)
	r, err := q.NotifiedStripeCapture(ctx, ledgerdb.NotifiedStripeCaptureParams{Mode: n.Mode, Merchant: n.Account, Payment: n.Payment})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	m := payments.Merchant{Store: r.Identity.String(), Source: r.Source, Generation: r.ConnectionGeneration, Provider: n.Provider, Mode: n.Mode, Account: n.Account}
	a := payments.Attempt{Merchant: m, Checkout: r.CheckoutID, Revision: r.QuoteRevision, Number: r.AttemptID, Amount: payments.Money{Minor: r.CapturedMinor, Currency: r.Currency}}
	rows, err := read(ctx, a, n.Payment)
	if err := disputeLookupError(ctx, err); err != nil {
		return err
	}
	if rows[n.Dispute] == "" {
		return payments.ErrUnknown
	}
	return recordDisputes(ctx, q, ledgerdb.RecordCaptureDisputesParams{ID: r.ID, Revision: r.DisputeRevision, ObservationSeq: r.DisputeObservationSeq}, rows)
}

func disputeLookupError(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return payments.ErrUnknown
	}
	return err
}

func recordDisputes(ctx context.Context, q *ledgerdb.Queries, target ledgerdb.RecordCaptureDisputesParams, rows map[string]payments.DisputeState) error {
	if len(rows) == 0 {
		return payments.ErrUnknown
	}
	for id, decision := range rows {
		if id == "" {
			return payments.ErrUnknown
		}
		switch decision {
		case payments.DisputeOpen, payments.DisputeLost, payments.DisputeCleared, payments.DisputeReview:
		default:
			return payments.ErrUnknown
		}
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	target.Decisions = raw
	accepted, err := q.RecordCaptureDisputes(ctx, target)
	if err == nil && accepted != 1 {
		return payments.ErrUnknown
	}
	return err
}
