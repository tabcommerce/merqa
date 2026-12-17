package paymentledger

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	ledger "tabcommerce.io/domain/payments"
	provider "tabcommerce.io/platform/payments"
)

type CheckoutResolver func(context.Context, provider.Merchant) (CheckoutProvider, error)

func resolveStripe(ctx context.Context, resolve CheckoutResolver, store, source, merchant string, generation int64) (*provider.Stripe, error) {
	p, err := resolve(ctx, provider.Merchant{Store: store, Source: source, Provider: "stripe", Mode: "test", Account: merchant, Generation: generation})
	if err != nil {
		return nil, err
	}
	stripe, ok := p.(*provider.Stripe)
	if !ok {
		return nil, provider.ErrUnauthorized
	}
	return stripe, nil
}

// Ordinary and recurring payments share the native ledger. A lookup failure
// must never turn a contract order into an ordinary checkout.
func PurchaseProviderAuthority(db *pgxpool.Pool, resolve CheckoutResolver, method string) CheckoutAuthority {
	ordinary := CheckoutProviderAuthority(resolve, method)
	q := ledgerdb.New(db)
	return func(ctx context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
		var p ledgerdb.PurchasePaymentRow
		if j.renewalClaim != nil {
			// Use the same preflight identity as the claimed charge. A stop
			// racing the claim is enforced by AdmitPurchase before confirmation,
			// so the unconfirmed intent can be cancelled and reconciled.
			p = *j.renewalClaim
		} else {
			var err error
			p, err = q.PurchasePayment(ctx, j.Checkout)
			if errors.Is(err, pgx.ErrNoRows) && j.renewal == nil && j.retry == nil {
				return ordinary(ctx, j)
			}
			if err != nil {
				return CheckoutObservation{}, err
			}
		}
		a := j.Payment
		if (j.Attempt != 1 && j.Attempt != 2) || j.Revision != 1 || a.Provider != "stripe" || a.Mode != "test" || j.NativeOrder != p.OrderID.Int64 || resolve == nil {
			return CheckoutObservation{}, ErrCheckoutConflict
		}
		s, err := resolveStripe(ctx, resolve, a.Store, a.Source, a.Account, a.Generation)
		if err != nil {
			return CheckoutObservation{}, err
		}
		return purchaseDispatch(ctx, q, s, j, p, method)
	}
}

func purchaseDispatch(ctx context.Context, q *ledgerdb.Queries, s *provider.Stripe, j CheckoutDispatch, p ledgerdb.PurchasePaymentRow, method string) (CheckoutObservation, error) {
	var out CheckoutObservation
	a, ref, cmd := j.Payment, j.Reference, j.Work.Command.ID
	retry := j.Attempt == 2
	interactive := p.Cycle == 1 || retry
	expected := p.MethodRef
	if retry {
		expected = ""
	}
	if p.CustomerRef != "" && (p.Merchant != a.Account || p.Mode != a.Mode || p.Generation != a.Generation || p.Source != a.Source) {
		return out, provider.ErrMismatch
	}
	if !interactive {
		if p.CustomerRef == "" || p.MethodRef == "" {
			return out, provider.ErrMismatch
		}
		method = p.MethodRef
		// Compare the authenticated provider result to the saved method, never
		// to a browser value or the non-secret placeholder in the worker quote.
		j.Frozen.TenderDigest = ledger.CheckoutTenderDigest(method)
	}
	if j.Work.Action == ledger.Charge {
		if ref != "" || j.RememberReference == nil || !retry && (p.Status != "pending" || p.AdmittedAt.Valid) || method == "" ||
			interactive && (!j.Buyer || ledger.CheckoutTenderDigest(method) != j.Frozen.TenderDigest) ||
			!interactive && (j.Buyer || !sameRenewal(p, j.renewal)) {
			return out, ErrCheckoutConflict
		}
		if retry {
			if !validPurchaseRetry(p, j.retry) || !retryRenewalBound(p, j.jobsVerifyKey, j.Store, j.Checkout) || method == p.MethodRef {
				return out, ErrCheckoutConflict
			}
			if err := retireDeclinedPurchase(ctx, s, j, p); err != nil {
				return out, err
			}
		}
		if interactive && p.CustomerRef == "" {
			customer, err := s.CreateTestCustomer(ctx, p.ContractID.String())
			if err != nil {
				return out, err
			}
			if err = single(q.SavePurchaseCustomer(ctx, ledgerdb.SavePurchaseCustomerParams{ContractID: p.ContractID, AuthorizationVersion: p.AuthorizationVersion, Source: a.Source, Merchant: a.Account, ConnectionGeneration: a.Generation, CustomerRef: customer})); err != nil {
				return out, err
			}
			p.CustomerRef = customer
		}
		var err error
		ref, err = s.CreateRecurring(ctx, a, cmd, p.CustomerRef, interactive)
		if err != nil {
			return out, err
		}
		if err = j.RememberReference(ctx, ref); err != nil {
			return out, err
		}
		admitted := false
		err = s.ConfirmRecurring(ctx, a, ref, cmd, p.CustomerRef, method, !interactive, func() error {
			err := single(q.AdmitPurchase(ctx, ledgerdb.AdmitPurchaseParams{Attempt: j.Attempt, Owner: p.CustomerID, OwnerVersion: p.OwnerVersion, DeclinedRef: p.DeclinedRef, Contract: p.ContractID, Cycle: p.Cycle, Due: p.DueAt, Version: p.ContractVersion, Auth: p.AuthorizationVersion, Quote: p.Quote, Intent: p.Intent, Customer: p.CustomerRef, Method: method, Ref: ref, Command: uuid.MustParse(cmd), Lease: j.Lease}))
			admitted = err == nil
			return err
		})
		if err != nil {
			// No confirmation was sent if the final admission failed. Cancel
			// the unconfirmed object, and still require a provider read below.
			if admitted || s.Cancel(ctx, a, ref, cmd) != nil {
				return out, err
			}
		}
	} else if ref == "" {
		o, err := s.Recover(ctx, a)
		if err != nil {
			return out, err
		}
		ref = o.Reference
	}
	if j.Work.Action == ledger.Cancel {
		if err := s.Cancel(ctx, a, ref, cmd); err != nil {
			return out, err
		}
	}
	if j.Work.Action == ledger.Reconfirm {
		if !j.Buyer || !p.AdmittedAt.Valid {
			return out, ErrCheckoutConflict
		}
		_, original, err := s.LookupRecurring(ctx, a, ref, p.CustomerRef, expected, !interactive)
		if err != nil || ledger.CheckoutTenderDigest(original) != j.Frozen.TenderDigest {
			return out, provider.ErrMismatch
		}
		err = s.ContinueRecurring(ctx, a, ref, cmd, p.CustomerRef, original, !interactive, func() error {
			return single(q.ContinuePurchase(ctx, ledgerdb.ContinuePurchaseParams{Attempt: j.Attempt, Checkout: j.Checkout, Command: uuid.MustParse(cmd), Lease: j.Lease, Ref: ref}))
		})
		if err != nil {
			return out, err
		}
	}
	o, attached, err := s.LookupRecurring(ctx, a, ref, p.CustomerRef, expected, !interactive)
	if err != nil {
		return out, err
	}
	if interactive && o.State == provider.Captured && expected == "" && ledger.CheckoutTenderDigest(attached) == j.Frozen.TenderDigest {
		if err = s.VerifyTestCard(ctx, p.CustomerRef, attached); err == nil {
			if _, err = q.SavePurchaseMethod(ctx, ledgerdb.SavePurchaseMethodParams{Retry: retry, ContractID: p.ContractID, AuthorizationVersion: p.AuthorizationVersion, CustomerRef: p.CustomerRef, Method: attached}); err != nil {
				return out, err
			}
		}
	}
	if !interactive && o.State == provider.AuthenticationRefused {
		// The first observation marks a challenge. A subsequent shopper
		// return can start an on-session confirmation of this same intent.
		out.Command, out.Provider, out.Funds = cmd, &o, ledger.CardChallenge
		if j.Buyer && j.Work.Action == ledger.ProviderState && p.BlockReason == "authentication_required" {
			out.Funds = ledger.CardConfirmation
		}
		return out, nil
	}
	return checkoutProviderOutcome(ctx, j, s, o, out)
}

// A declined manual intent can still accept another card. Before creating a
// second intent, retire the original and independently read its final state.
func retireDeclinedPurchase(ctx context.Context, s *provider.Stripe, j CheckoutDispatch, p ledgerdb.PurchasePaymentRow) error {
	original := j.Payment
	original.Number = 1
	offSession := p.Cycle > 1
	o, method, err := s.LookupRecurring(ctx, original, p.DeclinedRef, p.CustomerRef, p.MethodRef, offSession)
	if err != nil {
		return err
	}
	if o.State == provider.Canceled {
		return nil
	}
	if o.State != provider.AwaitingMethod || method == "" {
		return provider.ErrMismatch
	}
	declined, err := s.DeclinedMethod(ctx, original, p.DeclinedRef)
	if err != nil || declined != method {
		return provider.ErrMismatch
	}
	if err := s.Cancel(ctx, original, p.DeclinedRef, j.Work.Command.ID); err != nil {
		return err
	}
	o, _, err = s.LookupRecurring(ctx, original, p.DeclinedRef, p.CustomerRef, p.MethodRef, offSession)
	if err != nil {
		return err
	}
	if o.State != provider.Canceled {
		return provider.ErrMismatch
	}
	return nil
}
