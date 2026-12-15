package paymentledger

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	ledger "tabcommerce.io/domain/payments"
	"tabcommerce.io/platform/wake"
)

type ResolutionRequest struct {
	Store, Actor, Receipt, Command uuid.UUID
	Operation                      ledger.Operation
	ExpectedVersion, NativeVersion int64
	Holds                          []string
	Reason                         string
}
type ResolutionResult struct {
	Command uuid.UUID `json:"command_id"`
	State   string    `json:"state" enum:"pending,claimed,uncertain,completed,refused"`
}

func holdBits(names []string) (ledger.Holds, error) {
	var result ledger.Holds
	for _, s := range names {
		var bit ledger.Holds
		switch s {
		case "dispute":
			bit = ledger.Dispute
		case "manual_review":
			bit = ledger.ManualReview
		case "stock_shortfall":
			bit = ledger.StockShortfall
		case "unconfirmed_transfer":
			bit = ledger.UnconfirmedTransfer
		default:
			return 0, ErrCheckoutConflict
		}
		if result&bit != 0 {
			return 0, ErrCheckoutConflict
		}
		result |= bit
	}
	return result, nil
}

func (r ResolutionRequest) inspect(ctx context.Context, q *ledgerdb.Queries) (CheckoutDispatch, ledger.Ledger, ledgerdb.LockCheckoutAttemptRow, error) {
	var j CheckoutDispatch
	var l ledger.Ledger
	var a ledgerdb.LockCheckoutAttemptRow
	c, err := q.LockCheckoutResolutionCapture(ctx, r.Receipt)
	if errors.Is(err, pgx.ErrNoRows) {
		return j, l, a, ErrCheckoutConflict
	}
	if err != nil {
		return j, l, a, err
	}
	key := CheckoutKey{r.Store, c.CheckoutID, c.QuoteRevision, c.AttemptID}
	a, l, f, err := key.lock(ctx, q)
	if errors.Is(err, pgx.ErrNoRows) {
		return j, l, a, ErrCheckoutConflict
	}
	if err != nil {
		return j, l, a, err
	}
	saved, err := holdBits(c.WooHoldReasons)
	expected, e := holdBits(r.Holds)
	if err != nil || e != nil || expected != saved || c.Refunded || c.Disputed != (expected&ledger.Dispute != 0) || a.Source != c.Source || !a.ProviderRef.Valid || a.ProviderRef.String != c.PaymentReference || !c.WooOrderID.Valid || a.WooOrderID != c.WooOrderID || a.OrderVersion != c.OrderVersion || c.OrderVersion.Int64 != r.NativeVersion || a.Version != r.ExpectedVersion || l.Axes().Holds != expected {
		return j, l, a, ErrCheckoutConflict
	}
	reason := ledger.ManualReview
	if r.Operation == ledger.Replenish {
		reason = ledger.StockShortfall
	}
	// Validate the case before dispatch without modifying its ledger. Only the later
	// native receipt and current state may commit this transition.
	check := l
	if err := check.ResolveReview(l.Attempt(), l.Version(), r.Operation, expected, ledger.Native{Woo: ledger.Paid, Stock: ledger.Deducted, PaidMarker: true, Holds: expected &^ reason}); err != nil {
		return j, l, a, ErrCheckoutConflict
	}
	j = CheckoutDispatch{CheckoutKey: key, Generation: a.Generation, Reference: c.PaymentReference, NativeOrder: c.WooOrderID.Int64, NativeVersion: r.NativeVersion, Frozen: f, Inventory: a.InventoryIdentity,
		Work: ledger.Work{Action: r.Operation, Command: ledger.Command{ID: r.Command.String(), Operation: r.Operation}}, Review: &checkoutwire.CheckoutReview{Actor: r.Actor.String(), Receipt: r.Receipt.String(), Holds: r.Holds}}
	return j, l, a, nil
}

func ClaimResolution(ctx context.Context, db *pgxpool.Pool, r ResolutionRequest) (ResolutionResult, error) {
	if err := verifyIdentity(ctx, db, r.Store, ErrCheckoutConflict); err != nil {
		return ResolutionResult{}, err
	}
	var result ResolutionResult
	if r.Store == uuid.Nil || r.Actor == uuid.Nil || r.Receipt == uuid.Nil || r.Command == uuid.Nil || r.ExpectedVersion < 1 || r.NativeVersion < 1 || (r.Operation != ledger.Replenish && r.Operation != ledger.ApproveDiscrepancy) || len(r.Holds) == 0 || len(r.Holds) > 4 || len(r.Reason) > 500 || strings.TrimSpace(r.Reason) == "" || strings.IndexFunc(r.Reason, unicode.IsControl) >= 0 {
		return result, ErrCheckoutConflict
	}
	r.Holds = slices.Sorted(slices.Values(r.Holds))
	raw, err := json.Marshal(r)
	if err != nil {
		return result, err
	}
	digest := sha256.Sum256(raw)
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := ledgerdb.New(tx)
		// Serialize replays, competing commands and refunds at this original capture.
		if _, err := q.LockCheckoutResolutionCapture(ctx, r.Receipt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrCheckoutConflict
			}
			return err
		}
		old, err := q.GetCheckoutResolution(ctx, r.Command)
		if err == nil {
			if !bytes.Equal(old.SemanticDigest, digest[:]) {
				return ErrCheckoutConflict
			}
			result = ResolutionResult{r.Command, old.State}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		job, _, _, err := r.inspect(ctx, q)
		if err != nil {
			return err
		}
		receipt := pgtype.UUID{Bytes: r.Receipt, Valid: true}
		pending, err := q.PendingCheckoutResolution(ctx, receipt)
		if err != nil {
			return err
		}
		if pending {
			return ErrCheckoutConflict
		}
		err = single(q.CreateCheckoutResolution(ctx, ledgerdb.CreateCheckoutResolutionParams{CheckoutID: job.Checkout, QuoteRevision: job.Revision, AttemptID: job.Attempt, CommandID: r.Command, Digest: digest[:], Operation: string(r.Operation), ExpectedVersion: r.ExpectedVersion, ActorID: pgtype.UUID{Bytes: r.Actor, Valid: true}, ReceiptID: receipt, NativeVersion: pgtype.Int8{Int64: r.NativeVersion, Valid: true}, Holds: r.Holds, Reason: pgtype.Text{String: r.Reason, Valid: true}}))
		result = ResolutionResult{r.Command, "pending"}
		return err
	})
	return result, err
}

func projectResolution(ctx context.Context, db *pgxpool.Pool, native CheckoutAuthority, store, command uuid.UUID) error {
	lease := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	var job CheckoutDispatch
	var r ResolutionRequest
	var until time.Time
	var refused bool
	finish := ledgerdb.FinishCheckoutActionParams{CommandID: command, LeaseID: lease}
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := ledgerdb.New(tx)
		row, err := q.LeaseCheckoutResolution(ctx, ledgerdb.LeaseCheckoutResolutionParams{CommandID: command, LeaseID: lease})
		if err != nil {
			return err
		}
		finish.CheckoutID, finish.QuoteRevision, finish.AttemptID = row.CheckoutID, row.QuoteRevision, row.AttemptID
		r = ResolutionRequest{Store: store, Actor: row.ActorID.Bytes, Receipt: row.OriginalReceipt.Bytes, Command: command, Operation: ledger.Operation(row.Operation), ExpectedVersion: row.ExpectedVersion, NativeVersion: row.ExpectedOrderVersion.Int64, Holds: row.ExpectedHolds, Reason: row.Reason.String}
		job, _, _, err = r.inspect(ctx, q)
		if errors.Is(err, ErrCheckoutConflict) {
			refused = true
			finish.State = "refused"
			return single(q.FinishCheckoutAction(ctx, finish))
		}
		job.Lease = lease.Bytes
		until = row.LeaseUntil.Time
		return err
	})
	if err != nil || refused {
		return err
	}
	ioctx, cancel := context.WithDeadline(ctx, until)
	ob, ioErr := native(ioctx, job)
	cancel()
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := ledgerdb.New(tx)
		if ioErr != nil {
			finish.State = "uncertain"
			return single(q.FinishCheckoutAction(ctx, finish))
		}
		if ob.Refused && ob.Command == command.String() && ob.Order == job.NativeOrder && ob.Version == r.NativeVersion {
			finish.State = "refused"
			finish.WooReceipt, _ = json.Marshal(ob)
			return single(q.FinishCheckoutAction(ctx, finish))
		}
		_, l, a, err := r.inspect(ctx, q)
		if err != nil {
			return err
		}
		names, err := holdBits(r.Holds)
		if err != nil {
			return err
		}
		if ob.Command != command.String() || ob.Order != job.NativeOrder || ob.Version != r.NativeVersion+1 || ob.Native == nil || ob.Provider != nil {
			return ErrCheckoutConflict
		}
		if err = l.ResolveReview(l.Attempt(), l.Version(), r.Operation, names, *ob.Native); err != nil {
			return err
		}
		left := slices.Clone(r.Holds)
		target := "manual_review"
		if r.Operation == ledger.Replenish {
			target = "stock_shortfall"
		}
		left = slices.DeleteFunc(left, func(s string) bool { return s == target })
		err = single(q.AdvanceCheckoutCaptureProjection(ctx, ledgerdb.AdvanceCheckoutCaptureProjectionParams{CheckoutID: job.Checkout, QuoteRevision: job.Revision, AttemptID: job.Attempt, NewVersion: pgtype.Int8{Int64: ob.Version, Valid: true}, Reasons: left, WooOrderID: a.WooOrderID, PriorVersion: a.OrderVersion}))
		if err != nil {
			return err
		}
		if err := saveCheckout(ctx, q, a, l, "", ob.Order, ob.Version); err != nil {
			return err
		}
		finish.State = "completed"
		finish.WooReceipt, err = json.Marshal(ob)
		if err != nil {
			return err
		}
		return single(q.FinishCheckoutAction(ctx, finish))
	})
}

// RegisterResolutionSweep retries due commands in command ID order.
func RegisterResolutionSweep(s *wake.Scheduler, db *pgxpool.Pool, native CheckoutAuthority) error {
	q := ledgerdb.New(db)
	var cursor uuid.UUID
	return s.Register("checkout_resolution", func(ctx context.Context) (time.Time, error) {
		rows, err := q.DueCheckoutResolutions(ctx, cursor)
		if err != nil {
			return time.Time{}, err
		}
		for _, row := range rows {
			cursor = row.CommandID
			_ = projectResolution(ctx, db, native, row.Identity, row.CommandID)
		}
		if len(rows) > 0 {
			return time.Now().Add(5 * time.Second), nil
		}
		cursor = uuid.Nil
		return wake.DueTime(q.NextResolutionDeadline(ctx))
	})
}
