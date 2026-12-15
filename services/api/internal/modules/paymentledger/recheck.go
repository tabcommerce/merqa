package paymentledger

import (
	"context"
	"crypto/sha256"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	"tabcommerce.io/platform/payments"
)

var ErrWakeDenied = errors.New("payment wake not authorized")

// RecheckRefund resolves only the original journal entry. Consuming a wake is
// atomic, and does not keep its lease row locked across the provider call or
// Jobs' write to the native order.
func RecheckRefund(ctx context.Context, db *pgxpool.Pool, store, event uuid.UUID, digest, wake string, native *checkoutwire.RefundWitness, resolve RefundResolver) error {
	if err := verifyIdentity(ctx, db, store, ErrWakeDenied); err != nil {
		return err
	}
	q := ledgerdb.New(db)
	hash := sha256.Sum256([]byte(wake))
	r, err := q.ConsumeRefundWake(ctx, ledgerdb.ConsumeRefundWakeParams{EventID: event, Digest: digest, WakeHash: hash[:]})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrWakeDenied
	}
	if err != nil {
		return err
	}
	attest := func(q *ledgerdb.Queries) error {
		n, err := q.AttestRefundWake(ctx, ledgerdb.AttestRefundWakeParams{EventID: event, Digest: digest, JobID: r.JobID, CommandID: r.CommandID})
		if err == nil && n != 1 {
			return payments.ErrUnknown
		}
		return err
	}
	if native != nil {
		if native.Command != r.CommandID.String() || !r.ExpectedVersion.Valid || native.Version < 2 || native.ObservedVersion < native.Version {
			return ErrRefundConflict
		}
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			q := ledgerdb.New(tx)
			if err := refundTransition(q.AdvanceRefundVersion(ctx, ledgerdb.AdvanceRefundVersionParams{
				ID: r.ReceiptID, WooOrderID: pgtype.Int8{Int64: native.Order, Valid: true},
				ObservedVersion: native.ObservedVersion, PriorRefundsSha256: native.PriorRefundsSHA256,
			})); err != nil {
				return err
			}
			if err := ProjectRefund(ctx, tx, r.ReceiptID, r.CommandID, r.Reference, native.Order, native.Refund); err != nil {
				return err
			}
			return attest(q)
		})
	}
	if err := DispatchRefund(ctx, db, store, r.ReceiptID, r.CommandID, resolve); err != nil {
		return err
	}
	// Compete with hold allocation under the receipt lock, and take the native
	// order's current version again if it moved since the last wake. Commit the
	// version even though Jobs' witness needs another lease.
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := ledgerdb.New(tx)
		if _, err := q.LockRefundCapture(ctx, r.ReceiptID); err != nil {
			return err
		}
		return q.ReserveRefundVersion(ctx, r.CommandID)
	})
	if err != nil {
		return err
	}
	return attest(q)
}
