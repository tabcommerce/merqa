// Package paymentledger persists financial commands for the independent payments process.
package paymentledger

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	"tabcommerce.io/platform/payments"
)

var ErrRefundConflict = errors.New("refund conflicts with the original receipt, allocation or command")

// Net and Taxes are integer minor units in the original receipt currency. A
// decimal key identifies a product and shipping:<id> identifies delivery.
type Allocation struct {
	Quantity int64           `json:"quantity"`
	Net      int64           `json:"net"`
	Taxes    map[int64]int64 `json:"taxes"`
}

// Store and Actor must come from the authenticated Admin command, not its body.
type RefundRequest struct {
	Store, Actor, Receipt, Command uuid.UUID
	Currency                       string
	Lines                          map[string]Allocation
	OrderAmount                    *OrderAmount `json:",omitempty"`
	Manual                         bool         `json:",omitempty"`
	ExternalReference              string       // nonempty only for a merchant record of funds already returned
}

type RefundBalance struct {
	Amount        int64  `json:"amount_minor"`
	PriorRefunded int64  `json:"prior_refunded_minor"`
	State         string `json:"state"`
}

// allocate subtracts each original line/rate independently and caps the sum at
// the cash still available. Subtracting from a positive limit avoids overflow.
func allocate(left map[string]Allocation, claim map[string]Allocation, limit int64) (int64, error) {
	remaining := limit
	if len(claim) == 0 || len(claim) > 256 {
		return 0, ErrRefundConflict
	}
	for id, line := range claim {
		row, ok := left[id]
		_, shipping, err := sourceLine(id)
		if !ok || err != nil || (shipping && line.Quantity != 0) || line.Quantity < 0 || line.Quantity > row.Quantity || line.Net < 0 || line.Net > row.Net || line.Net > remaining || len(line.Taxes) > 32 {
			return 0, ErrRefundConflict
		}
		remaining -= line.Net
		row.Quantity -= line.Quantity
		row.Net -= line.Net
		nonempty := line.Quantity > 0 || line.Net > 0
		for rate, tax := range line.Taxes {
			available, ok := row.Taxes[rate]
			if !ok || rate <= 0 || tax < 0 || tax > available || tax > remaining {
				return 0, ErrRefundConflict
			}
			remaining -= tax
			row.Taxes[rate] = available - tax
			nonempty = nonempty || tax > 0
		}
		if !nonempty {
			return 0, ErrRefundConflict
		}
		left[id] = row
	}
	if remaining == limit {
		return 0, ErrRefundConflict
	}
	return limit - remaining, nil
}

// ClaimRefund commits only the intent. It calls neither the provider nor Jobs. An
// ambiguous online refund stays pending until its original provider read resolves.
func ClaimRefund(ctx context.Context, db *pgxpool.Pool, r RefundRequest) (RefundBalance, error) {
	if err := verifyIdentity(ctx, db, r.Store, ErrRefundConflict); err != nil {
		return RefundBalance{}, err
	}
	var balance RefundBalance
	if r.Store == uuid.Nil || r.Actor == uuid.Nil || r.Receipt == uuid.Nil || r.Command == uuid.Nil || len(r.ExternalReference) > 255 || strings.IndexFunc(r.ExternalReference, unicode.IsControl) >= 0 {
		return balance, ErrRefundConflict
	}
	payload, err := json.Marshal(r)
	if err != nil {
		return balance, err
	}
	digest := sha256.Sum256(payload)
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := ledgerdb.New(tx)
		cap, err := q.LockRefundCapture(ctx, r.Receipt)
		if err != nil {
			return err
		}
		prior, err := q.FindRefundCommand(ctx, r.Command)
		if err == nil {
			if prior.ReceiptID != r.Receipt || !bytes.Equal(prior.IntentDigest, digest[:]) {
				return ErrRefundConflict
			}
			balance = RefundBalance{prior.AmountMinor, prior.PriorRefunded, prior.State}
			if !prior.HasWake && (prior.State == "pending" || prior.State == "confirmed") {
				return q.InsertRefundRecheck(ctx, ledgerdb.InsertRefundRecheckParams{EventID: uuid.New(), CommandID: r.Command.String(), CheckoutID: cap.CheckoutID})
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		resolving, err := q.PendingCheckoutResolution(ctx, pgtype.UUID{Bytes: r.Receipt, Valid: true})
		if err != nil {
			return err
		}
		if resolving {
			return ErrRefundConflict
		}
		var left map[string]Allocation
		if cap.Currency != r.Currency || json.Unmarshal(cap.OriginalLines, &left) != nil {
			return ErrRefundConflict
		}
		rows, err := q.RefundAllocations(ctx, r.Receipt)
		if err != nil {
			return err
		}
		remaining := cap.CapturedMinor
		for _, prior := range rows {
			var lines map[string]Allocation
			if prior.State != "projected" || json.Unmarshal(prior.Lines, &lines) != nil {
				return ErrRefundConflict
			}
			amount, err := allocate(left, lines, remaining)
			if err != nil || amount != prior.AmountMinor {
				return ErrRefundConflict
			}
			remaining -= amount
		}
		if r.OrderAmount != nil {
			if len(r.Lines) != 0 || len(r.OrderAmount.Expected) == 0 {
				return ErrRefundConflict
			}
			r.Lines, err = splitRefund(left, *r.OrderAmount)
			if err != nil {
				return err
			}
		}
		amount, err := allocate(left, r.Lines, remaining)
		if err != nil {
			return err
		}
		kind, state := "online", "pending"
		if r.Manual || r.ExternalReference != "" {
			kind, state = "external", "confirmed"
		} else if cap.Disputed || cap.Provider == "bacs" || cap.Provider == "cod" || cap.Provider == "cheque" {
			return ErrRefundConflict
		}
		lines, err := json.Marshal(r.Lines)
		if err != nil {
			return err
		}
		balance = RefundBalance{amount, cap.CapturedMinor - remaining, state}
		err = q.InsertRefundCommand(ctx, ledgerdb.InsertRefundCommandParams{ReceiptID: r.Receipt, CommandID: r.Command, ActorID: r.Actor, IntentDigest: digest[:], AmountMinor: amount, PriorRefunded: balance.PriorRefunded, Lines: lines, Kind: kind, State: state, Reference: r.ExternalReference})
		if err != nil {
			return err
		}
		if state == "confirmed" {
			if err := q.ReserveRefundVersion(ctx, r.Command); err != nil {
				return err
			}
		}
		return q.InsertRefundRecheck(ctx, ledgerdb.InsertRefundRecheckParams{EventID: uuid.New(), CommandID: r.Command.String(), CheckoutID: cap.CheckoutID})
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.Is(err, pgx.ErrNoRows) || (errors.As(err, &pgErr) && (pgErr.Code == "23505" || pgErr.ConstraintName == "company_card_refund")) {
			err = ErrRefundConflict
		}
		return RefundBalance{}, err
	}
	return balance, nil
}

// ObserveRefund applies an authoritative read from the originally bound provider,
// never a webhook body or a user-supplied status. Failed/canceled reads release
// the allocation. An unknown result leaves the command and its balance intact.
func ObserveRefund(ctx context.Context, db *pgxpool.Pool, store, receipt, command uuid.UUID, obs payments.RefundObservation) error {
	if err := verifyIdentity(ctx, db, store, ErrRefundConflict); err != nil {
		return err
	}
	if obs.Reference == "" || len(obs.Reference) > 255 || strings.IndexFunc(obs.Reference, unicode.IsControl) >= 0 {
		return ErrRefundConflict
	}
	var outcome string
	switch obs.State {
	case payments.RefundPending, payments.RefundAction:
		outcome = "pending"
	case payments.RefundSucceeded:
		outcome = "confirmed"
	case payments.RefundFailed, payments.RefundCanceled:
		outcome = "failed"
	default:
		return ErrRefundConflict
	}
	return refundTransition(ledgerdb.New(db).RecordProviderRefund(ctx, ledgerdb.RecordProviderRefundParams{ReceiptID: receipt, CommandID: command, Reference: obs.Reference, Outcome: outcome, Currency: obs.Amount.Currency, AmountMinor: obs.Amount.Minor}))
}

// ProjectRefund records Jobs' receipt of the refund written to the native order.
// Replaying it after a lost response cannot consume the balance again.
func ProjectRefund(ctx context.Context, db ledgerdb.DBTX, receipt, command uuid.UUID, reference string, orderID, nativeID int64) error {
	if orderID <= 0 || nativeID <= 0 {
		return ErrRefundConflict
	}
	q := ledgerdb.New(db)
	n, err := q.RecordNativeRefund(ctx, ledgerdb.RecordNativeRefundParams{ReceiptID: receipt, CommandID: command, Reference: reference, OrderID: orderID, NativeID: nativeID, EventID: uuid.New()})
	if err != nil || n == 1 {
		return err
	}
	// A concurrent winner may have committed while the UPDATE waited for it.
	// Use a fresh snapshot to distinguish that same receipt from a conflict.
	ok, err := q.NativeRefundAlreadyProjected(ctx, ledgerdb.NativeRefundAlreadyProjectedParams{ReceiptID: receipt, CommandID: command, Reference: reference, OrderID: orderID, NativeID: nativeID})
	if err == nil && !ok {
		return ErrRefundConflict
	}
	return err
}

func refundTransition(n int64, err error) error {
	var pgErr *pgconn.PgError
	if (err == nil && n != 1) || (errors.As(err, &pgErr) && (pgErr.Code == "23505" || pgErr.ConstraintName == "company_card_refund")) {
		return ErrRefundConflict
	}
	return err
}
