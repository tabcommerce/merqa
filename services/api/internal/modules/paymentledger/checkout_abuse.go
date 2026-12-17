package paymentledger

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	ledger "tabcommerce.io/domain/payments"
)

// Take the financial budget in the same transaction as the command lease.
// Reads, cancellation, native renewal and recovery of a possibly sent command
// remain available when a shopper is cooling down.
func (d CheckoutDriver) admitFinancial(ctx context.Context, q *ledgerdb.Queries, key CheckoutKey, command uuid.UUID, mode string, now time.Time, preparing bool) error {
	if r := d.renewal; r != nil {
		if key.Checkout != r.CheckoutID.String || key.Attempt != 1 || key.Revision != 1 || mode != "test" {
			return ErrCheckoutConflict
		}
		if preparing {
			if err := currentCheckoutPolicy(ctx, q, key); err != nil {
				return err
			}
		}
		_, err := q.LockCheckoutSelectedGrant(ctx, ledgerdb.LockCheckoutSelectedGrantParams{CheckoutID: key.Checkout, QuoteRevision: key.Revision, AttemptID: key.Attempt})
		return err
	}
	a := d.Admission
	if a.Source == ([32]byte{}) || a.Request == uuid.Nil || !d.AdmissionExpires.After(now) || (a.Verdict != "" && a.Verdict != "verified" && a.Verdict != "none") {
		return ErrCheckoutConflict
	}
	if preparing {
		if err := currentCheckoutPolicy(ctx, q, key); err != nil {
			return err
		}
	}
	if err := q.LockCheckoutAdmission(ctx); err != nil {
		return err
	}
	_, err := q.LockCheckoutSelectedGrant(ctx, ledgerdb.LockCheckoutSelectedGrantParams{
		CheckoutID: key.Checkout, QuoteRevision: key.Revision, AttemptID: key.Attempt,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCheckoutConflict
	}
	if err != nil {
		return err
	}
	m := pgtype.Text{String: mode, Valid: true}
	w, err := q.CheckoutAdmissionWindow(ctx, ledgerdb.CheckoutAdmissionWindowParams{Source: a.Source[:], Mode: m, Preparing: preparing})
	if err != nil {
		return err
	}
	low := w.Unpaid >= 120 && int64(w.Unpaid)*10 >= int64(w.Online)*9
	var denied error
	switch {
	case w.CoolSeconds > 0 || w.Recent >= 10:
		denied = &ledger.PaymentCooldown{Seconds: int(max(w.RateSeconds, w.CoolSeconds))}
	case (w.Attack || low) && a.Verdict == "none":
		denied = ledger.ErrPaymentChallenge
	case (w.Attack || low) && a.Verdict == "" && w.Recent >= 1:
		denied = &ledger.PaymentCooldown{Seconds: int(w.RateSeconds)}
	}
	if denied != nil {
		if low && !w.Attack {
			return &checkoutConversionAttack{denied, ledgerdb.LatchCheckoutConversionAttackParams{Mode: m, Detected: pgtype.Timestamptz{Time: now, Valid: true}}}
		}
		return denied
	}
	if preparing {
		a.Request = uuid.NewSHA1(a.Request, []byte("prepare"))
	}
	mark := ledgerdb.MarkCheckoutAdmissionParams{Source: a.Source[:], Mode: m, LowConversion: low, CommandID: command, Request: a.Request, Expires: pgtype.Timestamptz{Time: d.AdmissionExpires, Valid: true}}
	n, err := q.MarkCheckoutAdmission(ctx, mark)
	if err != nil || n == 1 {
		return err
	}
	if preparing {
		return ErrCheckoutConflict
	}
	if err = single(q.JournalCheckoutAdmissionRetry(ctx, ledgerdb.JournalCheckoutAdmissionRetryParams{CommandID: command, Request: a.Request})); err != nil {
		return err
	}
	mark.CommandID = a.Request
	return single(q.MarkCheckoutAdmission(ctx, mark))
}

func recordAdmissionOutcome(ctx context.Context, q *ledgerdb.Queries, k CheckoutKey, paid bool) error {
	if err := q.LockCheckoutAdmission(ctx); err != nil {
		return err
	}
	result := "declined"
	if paid {
		result = "paid"
	}
	n, err := q.CheckoutAdmissionOutcome(ctx, ledgerdb.CheckoutAdmissionOutcomeParams{CheckoutID: k.Checkout, QuoteRevision: k.Revision, AttemptID: k.Attempt, Result: pgtype.Text{String: result, Valid: true}})
	if err != nil || n == 0 || paid {
		return err
	}
	return q.UpdateCheckoutDeclineWindows(ctx, ledgerdb.UpdateCheckoutDeclineWindowsParams{CheckoutID: k.Checkout, QuoteRevision: k.Revision, AttemptID: k.Attempt})
}

type checkoutConversionAttack struct {
	error
	anchor ledgerdb.LatchCheckoutConversionAttackParams
}

func (d CheckoutDriver) keepAdmissionDenial(ctx context.Context, err error) error {
	var trip *checkoutConversionAttack
	if !errors.As(err, &trip) {
		return err
	}
	// The denied attempt/lease is already rolled back. Record only the store
	// decision, which stays effective if the triggering cohort ages out.
	if e := pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
		q := ledgerdb.New(tx)
		if e := q.LockCheckoutAdmission(ctx); e != nil {
			return e
		}
		return single(q.LatchCheckoutConversionAttack(ctx, trip.anchor))
	}); e != nil {
		return e
	}
	return trip.error
}

func currentCheckoutPolicy(ctx context.Context, q *ledgerdb.Queries, key CheckoutKey) error {
	if err := q.LockCheckoutPolicyFields(ctx); err != nil {
		return err
	}
	ok, err := q.CheckoutPolicyCurrent(ctx, ledgerdb.CheckoutPolicyCurrentParams{CheckoutID: key.Checkout, QuoteRevision: key.Revision, AttemptID: key.Attempt})
	if err != nil {
		return err
	}
	if !ok {
		return ledger.ErrCheckoutPolicyChanged
	}
	return nil
}
