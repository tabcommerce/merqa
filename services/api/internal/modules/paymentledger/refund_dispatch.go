package paymentledger

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	"tabcommerce.io/platform/payments"
)

// RefundProvider is bound to the grant on the capture, not today's store settings.
type RefundProvider interface {
	Refund(context.Context, payments.Attempt, payments.RefundClaim, payments.StartRefund) (string, error)
	RecoverRefund(context.Context, payments.Attempt, payments.RefundClaim) (payments.RefundObservation, error)
	LookupRefund(context.Context, payments.Attempt, payments.RefundClaim, string) (payments.RefundObservation, error)
}

type RefundResolver func(context.Context, payments.Merchant) (RefundProvider, error)

func originalRefund(command uuid.UUID, r ledgerdb.RefundDispatchRow) (payments.Attempt, payments.RefundClaim) {
	m := payments.Merchant{Store: r.Identity.String(), Source: r.Source, Provider: r.Provider, Mode: r.Mode, Account: r.Merchant, Generation: r.ConnectionGeneration}
	a := payments.Attempt{Merchant: m, Checkout: r.CheckoutID, Revision: r.QuoteRevision, Number: r.AttemptID, Amount: payments.Money{Currency: r.Currency, Minor: r.CapturedMinor}}
	// A send the provider's rate limit handed back says so: an adapter whose
	// idempotency key may have lapsed looks for the first send's refund first.
	c := payments.RefundClaim{Order: r.ProviderOrder, Payment: r.PaymentReference, Command: command.String(), Amount: payments.Money{Currency: r.Currency, Minor: r.AmountMinor}, PriorRefunded: r.PriorRefunded, Resend: r.Deferred}
	return a, c
}

// DispatchRefund advances an existing Admin intent. It never creates a claim.
// All credential resolution and external I/O run outside a PG transaction.
func DispatchRefund(ctx context.Context, db *pgxpool.Pool, store, receipt, command uuid.UUID, resolve RefundResolver) error {
	q := ledgerdb.New(db)
	id := ledgerdb.RefundDispatchParams{ReceiptID: receipt, CommandID: command}
	r, err := q.RefundDispatch(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrRefundConflict
	}
	if err != nil {
		return err
	}
	if r.Identity != store {
		return ErrRefundConflict
	}
	if r.Kind == "external" || r.State != "pending" {
		return nil
	}
	if resolve == nil {
		return payments.ErrUnauthorized
	}
	if (!r.DispatchStarted || r.Deferred) && r.RefundReference == "" {
		// Nothing was sent, or the provider answered the last send with a rate
		// limit, and the original authority cannot return: release the claim
		// instead of blocking every later refund record on this receipt.
		n, err := q.AbandonUnsentRefund(ctx, ledgerdb.AbandonUnsentRefundParams{ReceiptID: receipt, CommandID: command})
		if err != nil || n == 1 {
			return err
		}
	}
	ref := r.RefundReference
	if r.Deferred && ref == "" && r.ResendSeconds > 0 {
		// The provider asked for this wait: no credential, send or read before it ends.
		return payments.Deferred{After: time.Duration(r.ResendSeconds) * time.Second}
	}
	a, c := originalRefund(command, r)
	client, err := resolve(ctx, a.Merchant)
	if err != nil {
		return err
	}
	if (!r.DispatchStarted || r.Deferred) && ref == "" {
		// The fence is won once per send: the first, and each one a provider's
		// rate limit handed back. Only a won fence can have reached the provider.
		// An adapter that finds the refund of a rate-limited send returns it
		// without asking for the fence: nothing is sent, the reference is kept
		// and read like any other.
		sent := false
		ref, err = client.Refund(ctx, a, c, func() error {
			won, err := q.StartRefundDispatch(ctx, ledgerdb.StartRefundDispatchParams{ReceiptID: receipt, CommandID: command})
			if err == nil && won != 1 {
				return payments.ErrUnknown
			}
			sent = err == nil
			return err
		})
		var wait payments.Deferred
		if sent && errors.As(err, &wait) {
			// Nothing was created. Keep the fence and the claim, and let the
			// same request go out again once the provider's wait is over.
			if _, deferErr := q.DeferRefundDispatch(ctx, ledgerdb.DeferRefundDispatchParams{ReceiptID: receipt, CommandID: command, Seconds: int32(wait.After / time.Second)}); deferErr != nil {
				return deferErr
			}
			return err
		}
		refused := sent && errors.Is(err, payments.ErrRefused)
		if refused || (!sent && errors.Is(err, payments.ErrMismatch)) {
			// The provider's facts disagreed before this send took the fence
			// (the first, or one a rate limit handed back: that answer created
			// nothing), or it refused the POST: no refund exists and this intent
			// cannot make one. End it so the receipt takes another refund or an
			// external record. A disagreement after the fence matches neither
			// row and stays pending, like every unknown outcome.
			n, failErr := q.FailUndeliveredRefund(ctx, ledgerdb.FailUndeliveredRefundParams{ReceiptID: receipt, CommandID: command, Fenced: refused})
			if failErr != nil || n == 1 {
				return failErr
			}
		}
		if err != nil {
			return err
		}
		if ref == "" {
			return payments.ErrUnknown
		}
		if err := refundTransition(q.RememberRefundReference(ctx, ledgerdb.RememberRefundReferenceParams{ReceiptID: receipt, CommandID: command, Reference: ref})); err != nil {
			return err
		}
	}
	return readRefund(ctx, db, r.Identity, id, client, a, c, ref)
}

func readRefund(ctx context.Context, db *pgxpool.Pool, store uuid.UUID, id ledgerdb.RefundDispatchParams, client RefundProvider, a payments.Attempt, c payments.RefundClaim, ref string) error {
	var obs payments.RefundObservation
	var err error
	if ref == "" {
		obs, err = client.RecoverRefund(ctx, a, c)
	} else {
		obs, err = client.LookupRefund(ctx, a, c, ref)
	}
	if err != nil {
		return err
	}
	return ObserveRefund(ctx, db, store, id.ReceiptID, id.CommandID, obs)
}
