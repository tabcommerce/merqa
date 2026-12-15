package paymentledger

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	ledger "tabcommerce.io/domain/payments"
)

// PayPal calls this after its final approval read and before its capture POST.
// The separately journaled renewal must finish while the same capture still
// owns the attempt. Neither the native dispatch nor the provider POST holds a transaction.
func (d CheckoutDriver) walletRenewal(ctx context.Context, j CheckoutDispatch, recovering bool) (bool, error) {
	parent := uuid.MustParse(j.Work.Command.ID)
	id := uuid.NewSHA1(parent, j.Lease[:])
	reason := pgtype.Text{String: "Hold for PayPal capture " + parent.String(), Valid: true}
	var noDispatch, needNative bool
	digest := sha256.Sum256([]byte("paypal-pre-capture-renewal/" + j.Work.Command.Digest))
	live := ledgerdb.LiveWalletCaptureParams{CheckoutID: j.Checkout, QuoteRevision: j.Revision, AttemptID: j.Attempt, CommandID: parent, LeaseID: pgtype.UUID{Bytes: j.Lease, Valid: true}, ProviderRef: pgtype.Text{String: j.Reference, Valid: true}, WooOrderID: pgtype.Int8{Int64: j.NativeOrder, Valid: true}, OrderVersion: pgtype.Int8{Int64: j.NativeVersion, Valid: true}, Version: int64(j.Work.Version) + 1}
	check := func(q *ledgerdb.Queries) error {
		ok, err := q.LiveWalletCapture(ctx, live)
		if err != nil {
			return err
		}
		if !ok {
			return ErrCheckoutConflict
		}
		return nil
	}
	childLease := uuid.New()
	err := pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
		q := ledgerdb.New(tx)
		if _, _, _, err := j.CheckoutKey.lock(ctx, q); err != nil {
			return err
		}
		if err := check(q); err != nil {
			return err
		}
		if !recovering {
			if err := single(q.JournalWalletRenewal(ctx, ledgerdb.JournalWalletRenewalParams{CheckoutID: j.Checkout, QuoteRevision: j.Revision, AttemptID: j.Attempt, CommandID: id, SemanticDigest: digest[:], ExpectedVersion: live.Version, ExpectedOrderVersion: live.OrderVersion, Reason: reason})); err != nil {
				return err
			}
		}
		h, err := q.OriginalWalletRenewal(ctx, ledgerdb.OriginalWalletRenewalParams{CheckoutID: j.Checkout, QuoteRevision: j.Revision, AttemptID: j.Attempt, Reason: reason})
		if recovering && errors.Is(err, pgx.ErrNoRows) {
			noDispatch = true
			return nil
		}
		if err != nil {
			return err
		}
		if h.State == "completed" && recovering {
			var receipt CheckoutObservation
			if json.Unmarshal(h.WooReceipt, &receipt) != nil || receipt.Command != h.CommandID.String() || receipt.Order != j.NativeOrder {
				return ErrCheckoutConflict
			}
			noDispatch = receipt.HoldRecovered
			return nil
		}
		if h.ExpectedOrderVersion != live.OrderVersion || len(h.SemanticDigest) != 32 || (!recovering && h.CommandID != id) {
			return ErrCheckoutConflict
		}
		id = h.CommandID
		copy(digest[:], h.SemanticDigest)
		j.CommandCreated = h.CreatedAt.Time
		needNative = true
		return single(q.LeaseCheckoutAction(ctx, ledgerdb.LeaseCheckoutActionParams{CheckoutID: j.Checkout, QuoteRevision: j.Revision, AttemptID: j.Attempt, CommandID: id, SemanticDigest: digest[:], LeaseID: pgtype.UUID{Bytes: childLease, Valid: true}, LeaseUntil: pgtype.Timestamptz{Time: j.Work.Until, Valid: true}}))
	})
	if err != nil {
		return false, err
	}
	if !needNative {
		return noDispatch, nil
	}
	j.Work.Command.Digest = hex.EncodeToString(digest[:])
	j.Work.Command.ID = id.String()
	j.Work.Command.Operation = ledger.Renew
	j.Work.Action = ledger.Renew
	if recovering {
		j.Work.Action = ledger.WooState
	}
	j.Lease = childLease
	ob, err := d.Native(ctx, j)
	if err != nil {
		// Unlock an ambiguous child for an original-receipt lookup. Expiry
		// provides the same recovery when the process loses its context.
		_, _ = ledgerdb.New(d.DB).FinishCheckoutAction(ctx, ledgerdb.FinishCheckoutActionParams{CheckoutID: j.Checkout, QuoteRevision: j.Revision, AttemptID: j.Attempt, CommandID: id, LeaseID: pgtype.UUID{Bytes: childLease, Valid: true}, State: "uncertain"})
		return false, err
	}
	if ob.Command != id.String() || ob.Order != j.NativeOrder || ob.Version <= j.NativeVersion || ob.Native == nil || !ob.Native.Renewed || ob.Native.Stock != ledger.Reserved || ob.Native.Woo != ledger.Pending || ob.Native.Holds != 0 || (!recovering && !ob.Native.RenewAt.After(j.Work.Until)) {
		return false, ErrCheckoutConflict
	}
	ob.HoldRecovered = recovering
	receipt, err := json.Marshal(ob)
	if err != nil {
		return false, err
	}
	err = pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
		q := ledgerdb.New(tx)
		if _, _, _, err := j.CheckoutKey.lock(ctx, q); err != nil {
			return err
		}
		if err := check(q); err != nil {
			return err
		}
		if err := single(q.FinishCheckoutAction(ctx, ledgerdb.FinishCheckoutActionParams{CheckoutID: j.Checkout, QuoteRevision: j.Revision, AttemptID: j.Attempt, CommandID: id, LeaseID: pgtype.UUID{Bytes: childLease, Valid: true}, State: "completed", WooReceipt: receipt})); err != nil {
			return err
		}
		return single(q.RecordWalletHoldVersion(ctx, ledgerdb.RecordWalletHoldVersionParams{CheckoutID: j.Checkout, QuoteRevision: j.Revision, AttemptID: j.Attempt, PriorVersion: j.NativeVersion, NewVersion: ob.Version, JournalVersion: live.Version}))
	})
	return recovering, err
}
