package paymentledger

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	"tabcommerce.io/platform/payments"
)

// AuthorizeHoldWrite checks the provider decision once more, just before Jobs
// writes the hold to the native order, and exchanges the wake for the write.
func AuthorizeHoldWrite(ctx context.Context, db *pgxpool.Pool, store, event uuid.UUID, digest, wake string) (checkoutwire.HoldPermit, error) {
	if err := verifyIdentity(ctx, db, store, ErrWakeDenied); err != nil {
		return checkoutwire.HoldPermit{}, err
	}
	hash := sha256.Sum256([]byte(wake))
	permit := checkoutwire.HoldPermit{Policy: "post_original", Wake: uuid.NewString()}
	next := sha256.Sum256([]byte(permit.Wake))
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := ledgerdb.New(tx)
		r, err := q.LockHoldWake(ctx, ledgerdb.LockHoldWakeParams{EventID: event, Digest: digest, WakeHash: hash[:]})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrWakeDenied
		}
		if err != nil {
			return err
		}
		if !r.HoldVersion.Valid || !r.OrderVersion.Valid {
			return ErrWakeDenied
		}
		if !r.Required && (r.Disputed || r.SiblingDisputed) {
			permit.Policy = "retain_dispute"
		}
		return refundTransition(q.ExchangeHoldWriteWake(ctx, ledgerdb.ExchangeHoldWriteWakeParams{EventID: event, WakeHash: hash[:], NextHash: next[:]}))
	})
	if err != nil {
		return checkoutwire.HoldPermit{}, err
	}
	return permit, nil
}

// RecheckHold gives the hold the native order's current version before Jobs may
// write it, or records Jobs' witness of the written hold. No transaction spans
// the write itself.
func RecheckHold(ctx context.Context, db *pgxpool.Pool, store, event uuid.UUID, digest, wake string, native *checkoutwire.HoldWitness) error {
	if err := verifyIdentity(ctx, db, store, ErrWakeDenied); err != nil {
		return err
	}
	hash := sha256.Sum256([]byte(wake))
	resolved := false
	var pending error = payments.ErrUnknown
	var reasons []string
	var validReasons bool
	if native != nil {
		reasons = slices.Clone(native.Reasons)
		validReasons = checkoutwire.ValidHoldReasons(reasons)
	}
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := ledgerdb.New(tx)
		r, err := q.LockHoldWake(ctx, ledgerdb.LockHoldWakeParams{EventID: event, Digest: digest, WakeHash: hash[:]})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrWakeDenied
		}
		if err != nil {
			return err
		}
		switch {
		case native != nil:
			if !r.WooOrderID.Valid || native.Order != r.WooOrderID.Int64 || native.Command != event.String() || !r.HoldVersion.Valid || !r.OrderVersion.Valid || native.Version < 2 || native.ObservedVersion < native.Version || !validReasons || (native.Retained && r.Required) || slices.Contains(reasons, "dispute") != (r.Required || native.Retained) {
				pending = ErrRefundConflict
				break // Consume the authorized wake but do not advance the receipt.
			}
			if err = refundTransition(q.AttestHoldVersion(ctx, ledgerdb.AttestHoldVersionParams{ID: r.ID, OrderID: native.Order, ObservedVersion: native.ObservedVersion, Reasons: reasons})); err != nil {
				return err
			}
			resolved = true
		case !r.HoldVersion.Valid && r.Required != r.Disputed:
			resolved = true // Superseded before it could have reached the order.
		case r.OrderVersion.Valid:
			_, err = q.SetHoldNativeVersion(ctx, event)
			if err != nil {
				return err
			}
		}
		return refundTransition(q.FinishHoldWake(ctx, ledgerdb.FinishHoldWakeParams{EventID: event, Resolved: resolved, WakeHash: hash[:]}))
	})
	if err == nil && !resolved {
		return pending
	}
	return err
}
