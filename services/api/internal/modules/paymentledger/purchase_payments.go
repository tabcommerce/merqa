package paymentledger

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	ledger "tabcommerce.io/domain/payments"
	"tabcommerce.io/platform/wake"
)

func sameRenewal(p ledgerdb.PurchasePaymentRow, r *ledgerdb.PurchaseDispatchesRow) bool {
	return r != nil && p.ContractID == r.ContractID && p.Cycle == r.Cycle && p.OrderID == r.OrderID && p.DueAt.Time.Equal(r.DueAt.Time) &&
		p.ContractVersion == r.ContractVersion && p.AuthorizationVersion == r.AuthorizationVersion &&
		bytes.Equal(p.Intent, r.Intent) && bytes.Equal(p.Quote, r.Quote)
}

func purchaseOrderMatches(p ledgerdb.PurchasePaymentRow, a CheckoutIntent, f FrozenCheckout) bool {
	var inventory struct{ Order int64 }
	var quote ledger.RenewalQuote
	if a.Provider != "stripe" || a.Mode != "test" || a.Revision != 1 || len(f.Quote.Items) != 1 ||
		json.Unmarshal(a.Inventory, &inventory) != nil || inventory.Order <= 0 || inventory.Order != p.OrderID.Int64 ||
		json.Unmarshal(p.Quote, &quote) != nil || quote.Total != f.Minor || quote.Currency != p.Currency || f.Quote.Currency != p.Currency {
		return false
	}
	line := f.Quote.Items[0]
	if line.Product != p.ProductID || line.Variant != p.VariantID.Int64 || line.Quantity != p.Quantity {
		return false
	}
	return true
}

func matchesPurchase(p ledgerdb.PurchasePaymentRow, a CheckoutIntent, f FrozenCheckout, r *ledgerdb.PurchaseDispatchesRow) bool {
	if a.Attempt != 1 || !purchaseOrderMatches(p, a, f) {
		return false
	}
	if p.Cycle == 1 {
		return r == nil
	}
	n := strconv.Itoa(int(p.Cycle))
	return sameRenewal(p, r) && r.CheckoutID.String == a.Checkout && a.Change == uuid.NewSHA1(p.ContractID, []byte("replenishment/"+n)) &&
		f.TenderDigest == ledger.CheckoutTenderDigest("recurring:"+p.ContractID.String()+":"+n)
}

func validPurchaseRetry(p ledgerdb.PurchasePaymentRow, r *ledger.PurchaseRetry) bool {
	var quoted ledger.RenewalQuote
	return r != nil && p.ContractID == r.Contract && p.Cycle == r.Cycle && p.CustomerID == r.CustomerID && p.OwnerVersion == r.Version &&
		p.CurrentAuthorization == p.AuthorizationVersion && p.Status == "failed" && p.BlockReason == "payment_declined" &&
		p.OwnerStatus == "paused" && p.OwnerBlock == "payment_declined" && p.AdmittedAt.Valid && p.DeclinedRef != "" &&
		p.CustomerRef != "" && p.Mode == "test" && json.Unmarshal(p.Quote, &quoted) == nil && quoted == r.Quote
}

func retryRenewalBound(p ledgerdb.PurchasePaymentRow, key ed25519.PublicKey, store uuid.UUID, checkout string) bool {
	if p.Cycle == 1 {
		return true
	}
	original, err := ledger.VerifyRenewal(key, p.Intent, p.ContractID, p.Cycle, p.ContractVersion, p.AuthorizationVersion, p.OrderID.Int64, p.Quote, p.DueAt.Time)
	return err == nil && original.Store == store && original.Checkout == checkout && original.Source == p.Source && original.Merchant == p.Merchant && original.ConnectionGeneration == p.Generation
}

func (d CheckoutDriver) checkPurchaseRetry(ctx context.Context, p ledgerdb.PurchasePaymentRow, a CheckoutIntent, f FrozenCheckout) error {
	if a.Attempt != 2 || d.renewal != nil || !validPurchaseRetry(p, d.Retry) || !purchaseOrderMatches(p, a, f) ||
		p.Source != a.Source || p.Merchant != a.Merchant || p.Generation != a.ConnectionGeneration || ledger.CheckoutTenderDigest(p.MethodRef) == f.TenderDigest {
		return ErrCheckoutConflict
	}
	if !retryRenewalBound(p, d.JobsVerifyKey, a.Store, a.Checkout) {
		return ErrCheckoutConflict
	}
	old, err := ledgerdb.New(d.DB).OriginalDeclinedPurchase(ctx, ledgerdb.OriginalDeclinedPurchaseParams{Checkout: a.Checkout, Purchase: p.OrderID.Int64, Reference: p.DeclinedRef, Inventory: a.Inventory})
	if err != nil {
		return ErrCheckoutConflict
	}
	var prior FrozenCheckout
	if json.Unmarshal(old.FrozenQuote, &prior) != nil || !a.AbandonAt.Equal(old.AbandonAt.Time) || !prior.Issued.Equal(f.Issued) || !prior.Expires.Equal(f.Expires) || prior.Minor != f.Minor || prior.Scale != f.Scale || prior.TenderDigest == f.TenderDigest || !reflect.DeepEqual(prior.Quote, f.Quote) {
		return ErrCheckoutConflict
	}
	return nil
}

func (d CheckoutDriver) checkPurchase(ctx context.Context, a CheckoutIntent, f FrozenCheckout) error {
	p, err := ledgerdb.New(d.DB).PurchasePayment(ctx, a.Checkout)
	if errors.Is(err, pgx.ErrNoRows) && d.renewal == nil && d.Retry == nil {
		return nil
	}
	if err != nil {
		return err
	}
	if d.Retry != nil {
		return d.checkPurchaseRetry(ctx, p, a, f)
	}
	if !matchesPurchase(p, a, f, d.renewal) {
		return ErrCheckoutConflict
	}
	// A worker can retain a signed row across cancellation or a stop/start.
	// Reject it before opening checkout or reserving stock. Once admitted,
	// the original payment must still be observable through reconciliation.
	if d.renewal != nil && !p.AdmittedAt.Valid && !pendingRenewalCurrent(p) {
		return ErrCheckoutConflict
	}
	return nil
}

func pendingRenewalCurrent(p ledgerdb.PurchasePaymentRow) bool {
	return p.Status == "pending" && p.OwnerStatus == "active" && p.OwnerBlock == "" &&
		p.OwnerVersion == p.ContractVersion && p.CurrentAuthorization == p.AuthorizationVersion
}

// A signed worker intent can start exactly the named attempt. It cannot grant
// shopper authority or bypass the current checkout policy and selected grant.
func (d CheckoutDriver) dispatchRenewal(ctx context.Context, key ed25519.PublicKey, r ledgerdb.PurchaseDispatchesRow) error {
	a, err := ledger.VerifyRenewal(key, r.Intent, r.ContractID, r.Cycle, r.ContractVersion, r.AuthorizationVersion, r.OrderID.Int64, r.Quote, r.DueAt.Time)
	if err != nil || a.Checkout != r.CheckoutID.String {
		return ErrCheckoutConflict
	}
	d.renewal = &r
	if err = d.AdmitCheckout(ctx, a); err != nil {
		return err
	}
	for range 4 {
		axes, err := d.Step(ctx, CheckoutKey{a.Store, a.Checkout, a.Revision, a.Attempt})
		if err != nil || axes.Eligibility == ledger.Eligible || axes.Stock == ledger.Shortfall || axes.Funds == ledger.Processing || axes.Funds == ledger.RequiresAction || axes.Stock == ledger.Released {
			return err
		}
	}
	return nil
}

func (d CheckoutDriver) RegisterRenewals(s *wake.Scheduler, key ed25519.PublicKey) error {
	if len(key) != ed25519.PublicKeySize {
		return ErrCheckoutConflict
	}
	q := ledgerdb.New(d.DB)
	start := ledgerdb.PurchaseDispatchesParams{AfterDue: pgtype.Timestamptz{Time: time.Unix(0, 0), Valid: true}}
	cursor := start
	return s.Register("purchase_renewals", func(ctx context.Context) (time.Time, error) {
		rows, err := q.PurchaseDispatches(ctx, cursor)
		if err != nil {
			return time.Time{}, err
		}
		for _, r := range rows {
			cursor = ledgerdb.PurchaseDispatchesParams{AfterDue: r.DueAt, AfterID: r.ContractID}
			_ = d.dispatchRenewal(ctx, key, r)
		}
		if len(rows) > 0 {
			return time.Now().Add(5 * time.Second), nil
		}
		if cursor.AfterID != uuid.Nil {
			cursor = start
			return time.Now().Add(15 * time.Second), nil
		}
		return time.Time{}, nil
	})
}

func purchaseOutcome(a ledger.Axes, bound, uncertain bool) (o ledgerdb.SetPurchaseOutcomeParams) {
	switch {
	case a.Funds == ledger.Captured:
		o.Outcome = "captured"
		switch {
		case a.Stock == ledger.Shortfall:
			o.Status, o.Reason = "paid", "stock_shortfall"
		case a.Woo == ledger.Paid && a.Stock == ledger.Deducted:
			o.Status = "paid"
			if !bound {
				o.Reason = "card_unavailable"
			} else if a.Eligibility != ledger.Eligible {
				o.Reason = "fulfillment_hold"
			}
		default:
			o.Status, o.Reason = "processing", "settlement_pending"
		}
	case a.Funds == ledger.Cancelled:
		o.Status, o.Outcome, o.Reason = "failed", "cancelled", "payment_cancelled"
	case a.Funds == ledger.Failed:
		o.Status, o.Outcome, o.Reason = "failed", "declined", "payment_declined"
	case uncertain:
		o.Status, o.Outcome, o.Reason = "processing", "unknown", "payment_unknown"
	case a.Funds == ledger.RequiresAction:
		o.Status, o.Outcome, o.Reason = "processing", "requires_action", "authentication_required"
	case a.Funds == ledger.Processing:
		o.Status, o.Outcome, o.Reason = "processing", "processing", "payment_processing"
	}
	return
}

// The checkout checkpoint, native settlement, contract state and event are
// committed together. A capture never gets forgotten if storage of a card fails.
func syncPurchase(ctx context.Context, q *ledgerdb.Queries, key CheckoutKey, f FrozenCheckout, axes ledger.Axes, uncertain bool) error {
	// The last available unit may be taken between the worker's quote and
	// native reservation. This is a stock failure before card admission.
	shortage := axes.Funds == ledger.Unpaid && axes.Stock == ledger.Shortfall && !uncertain
	if axes.Funds == ledger.Unpaid && !uncertain && !shortage {
		return nil
	}
	p, err := q.PurchasePayment(ctx, key.Checkout)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	bound := p.MethodRef != "" && (key.Attempt == 1 || ledger.CheckoutTenderDigest(p.MethodRef) == f.TenderDigest)
	out := purchaseOutcome(axes, bound, uncertain)
	if shortage && key.Attempt == 1 && p.Cycle > 1 && p.Status == "pending" && !p.AdmittedAt.Valid {
		out.Status, out.Reason = "blocked", "shortage"
	}
	if out.Status == "" || p.Status == "paid" || p.Status == "failed" || p.Status == "skipped" {
		return nil
	}
	out.Checkout, out.Attempt = key.Checkout, key.Attempt
	return q.SetPurchaseOutcome(ctx, out)
}

// ReplaceCard updates only the currently owned, unchanged authorization. A
// failed provider read or concurrent cancellation leaves the old card in place.
func ReplaceCard(ctx context.Context, db *pgxpool.Pool, store uuid.UUID, in ledger.ReplaceCardRequest, resolve CheckoutResolver) error {
	q := ledgerdb.New(db)
	now, err := CheckoutTime(ctx, db)
	if err != nil {
		return err
	}
	if in.Issued > now.Unix()+5 || in.Issued <= now.Unix()-60 {
		return ErrCheckoutConflict
	}
	row, err := q.PurchaseCard(ctx, ledgerdb.PurchaseCardParams{ID: in.Contract, CustomerID: in.CustomerID, Version: in.Version})
	if err != nil {
		return err
	}
	stripe, err := resolveStripe(ctx, resolve, store.String(), row.Source, row.Merchant, row.ConnectionGeneration)
	if err != nil {
		return err
	}
	setup, method, err := stripe.ReplaceTestCard(ctx, in.Admission.Request.String(), row.CustomerRef, in.Method)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := ledgerdb.New(tx)
		if _, err := q.LockPurchaseOwner(ctx, ledgerdb.LockPurchaseOwnerParams{ID: in.Contract, CustomerID: in.CustomerID, Version: in.Version}); err != nil {
			return err
		}
		return single(q.ReplacePurchaseCard(ctx, ledgerdb.ReplacePurchaseCardParams{ID: in.Contract, CustomerID: in.CustomerID, Version: in.Version, Customer: row.CustomerRef, Method: method, Setup: setup}))
	})
}
