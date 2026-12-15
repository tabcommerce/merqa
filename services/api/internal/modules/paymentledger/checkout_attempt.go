package paymentledger

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	ledger "tabcommerce.io/domain/payments"
	"tabcommerce.io/platform/db"
)

var ErrCheckoutConflict = errors.New("checkout attempt conflicts with the original intent")

// CheckoutIntent is issued by the Storefront after it placed the native order for
// this checkout. Provider credentials and shopper payment data stay out of it.
type CheckoutIntent = ledger.CheckoutIntent
type CheckoutConsent = ledger.CheckoutConsent

// BeginCheckout commits the original attempt and its first logical command together.
// The unique purchase fence also serializes concurrent callers using different revisions.
func BeginCheckout(ctx context.Context, db *pgxpool.Pool, a CheckoutIntent) error {
	return persistCheckout(ctx, db, a, true, nil)
}

func persistCheckout(ctx context.Context, db *pgxpool.Pool, a CheckoutIntent, create bool, driver *CheckoutDriver) error {
	if err := verifyIdentity(ctx, db, a.Store, ErrCheckoutConflict); err != nil {
		return err
	}
	if a.Store == uuid.Nil || a.Change == uuid.Nil || a.Prepare == uuid.Nil || a.AbandonAt.IsZero() {
		return ErrCheckoutConflict
	}
	a.AbandonAt = a.AbandonAt.UTC().Truncate(time.Microsecond)
	fields := ledgerdb.InsertCheckoutAttemptParams{CheckoutID: a.Checkout, QuoteRevision: a.Revision, AttemptID: a.Attempt, Source: a.Source, Generation: a.Generation, FrozenQuote: a.Quote, InventoryIdentity: a.Inventory, CartChangeID: a.Change, AbandonAt: pgtype.Timestamptz{Time: a.AbandonAt, Valid: true}, Provider: a.Provider, Mode: a.Mode, Merchant: a.Merchant, ConnectionGeneration: a.ConnectionGeneration}
	if c := a.Consent; c != nil {
		if c.Subject == uuid.Nil || c.Version <= 0 || c.Purpose == "" {
			return ErrCheckoutConflict
		}
		fields.ConsentSubject = pgtype.UUID{Bytes: c.Subject, Valid: true}
		fields.ConsentVersion = pgtype.Int8{Int64: c.Version, Valid: true}
		fields.ConsentPurpose = pgtype.Text{String: c.Purpose, Valid: true}
		fields.ConsentGranted = pgtype.Bool{Bool: c.Granted, Valid: true}
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return ErrCheckoutConflict
	}
	// Canonicalize JSON objects without passing minor units through floating point.
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value map[string]any
	if err = dec.Decode(&value); err != nil {
		return ErrCheckoutConflict
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(canonical)
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := ledgerdb.New(tx)
		var inserted int64
		if create {
			if err := q.LockCheckoutCreation(ctx, a.Checkout); err != nil {
				return err
			}
			inserted, err = q.InsertCheckoutAttempt(ctx, fields)
			if err != nil {
				var constraint *pgconn.PgError
				if errors.As(err, &constraint) && constraint.Code == "23514" || platformdb.Raised(err,
					"invalid named allocation", "named allocation unavailable", "named inventory version unavailable",
					"committed checkout revision changed", "expected initial checkout attempt",
					"prior payment is not available for retry", "retry requires a confirmed decline and a fresh tender") {
					return errors.Join(ErrCheckoutConflict, err)
				}
				return err
			}
		}
		if inserted == 0 {
			old, err := q.OriginalPrepareDigest(ctx, ledgerdb.OriginalPrepareDigestParams{CheckoutID: a.Checkout, QuoteRevision: a.Revision, AttemptID: a.Attempt, CommandID: a.Prepare})
			if errors.Is(err, pgx.ErrNoRows) || err == nil && !bytes.Equal(old, digest[:]) {
				return ErrCheckoutConflict
			}
			return err
		}
		inserted, err = q.InsertInitialPrepare(ctx, ledgerdb.InsertInitialPrepareParams{CheckoutID: a.Checkout, QuoteRevision: a.Revision, AttemptID: a.Attempt, CommandID: a.Prepare, SemanticDigest: digest[:]})
		if err == nil && inserted != 1 {
			return ErrCheckoutConflict
		}
		if err == nil && driver != nil {
			clock, e := q.CheckoutClock(ctx)
			if e != nil {
				return e
			}
			return driver.admitFinancial(ctx, q, CheckoutKey{a.Store, a.Checkout, a.Revision, a.Attempt}, a.Prepare, a.Mode, clock.Time, true)
		}
		return err
	})
}
