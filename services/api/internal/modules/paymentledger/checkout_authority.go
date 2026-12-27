package paymentledger

import (
	"context"
	"time"

	"github.com/google/uuid"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	ledger "tabcommerce.io/domain/payments"
	provider "tabcommerce.io/platform/payments"
)

// The original grant resolver returns only providers present in this edition.
type CheckoutProvider interface {
	Create(context.Context, provider.Attempt, string) (string, error)
}
type paymentIntentProvider interface {
	CheckoutProvider
	Lookup(context.Context, provider.Attempt, string) (provider.Observation, error)
	Cancel(context.Context, provider.Attempt, string, string) error
	Recover(context.Context, provider.Attempt) (provider.Observation, error)
}
type cardContinuation interface {
	AttachedMethod(context.Context, provider.Attempt, string) (string, provider.State, error)
	Challenge(context.Context, provider.Attempt, string, string) (string, error)
	Reconfirm(context.Context, provider.Attempt, string, string, string) error
}
type checkoutWallet interface {
	CheckoutProvider
	CheckoutOrder(context.Context, provider.Attempt, string) (provider.Observation, error)
	LookupCapture(context.Context, provider.Attempt, string) (provider.Observation, error)
	ApprovalURL(context.Context, provider.Attempt, string) (string, error)
	Abandon(context.Context, provider.Attempt, string) (provider.Observation, error)
	Capture(context.Context, provider.Attempt, string, string, func(context.Context, provider.Attempt, string, string) error) error
}

func CheckoutProviderAuthority(resolve func(context.Context, provider.Merchant) (CheckoutProvider, error), method string) CheckoutAuthority {
	return func(ctx context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
		var out CheckoutObservation
		if resolve == nil {
			return out, provider.ErrUnauthorized
		}
		p, err := resolve(ctx, j.Payment.Merchant)
		if err != nil {
			return out, err
		}
		ref := j.Reference
		if j.Work.Action == ledger.Charge {
			if ref != "" {
				return out, ErrCheckoutConflict
			}
			ref, err = p.Create(ctx, j.Payment, j.Work.Command.ID)
			if err != nil {
				return out, err
			}
			if j.RememberReference != nil {
				if err = j.RememberReference(ctx, ref); err != nil {
					return out, err
				}
			}
		}
		if j.Payment.Provider == "paypal" {
			return walletCheckout(ctx, j, p, ref)
		}
		o, err := intentCheckout(ctx, j, p, ref, method)
		if err != nil {
			return out, err
		}
		return checkoutProviderOutcome(ctx, j, p, o, out)
	}
}

func walletCheckout(ctx context.Context, j CheckoutDispatch, p CheckoutProvider, ref string) (CheckoutObservation, error) {
	var out CheckoutObservation
	var o provider.Observation
	var err error
	w, ok := p.(checkoutWallet)
	if !ok || ref == "" {
		return out, provider.ErrUnknown
	}
	switch j.Work.Action {
	case ledger.Capture:
		if j.RenewCapture == nil {
			return out, ErrCheckoutConflict
		}
		err = w.Capture(ctx, j.Payment, ref, j.Work.Command.ID, func(ctx context.Context, a provider.Attempt, order, command string) error {
			if a != j.Payment || order != ref || command != j.Work.Command.ID {
				return ErrCheckoutConflict
			}
			return j.RenewCapture(ctx)
		})
		if err != nil {
			return out, err
		}
		o, err = w.LookupCapture(ctx, j.Payment, ref)
	case ledger.Cancel:
		o, err = w.Abandon(ctx, j.Payment, ref)
	case ledger.Charge, ledger.ProviderState:
		if j.Work.Command.Operation == ledger.Capture && !j.CaptureNotSent {
			o, err = w.LookupCapture(ctx, j.Payment, ref)
		} else if j.Work.Command.Operation == ledger.Cancel {
			o, err = w.Abandon(ctx, j.Payment, ref)
		} else {
			o, err = w.CheckoutOrder(ctx, j.Payment, ref)
			// As in Abandon, an approval without a capture is still an
			// abandoned wallet. It must never authorize another capture.
			if j.releasedWallet && (o.State == provider.WalletApproved || o.State == provider.RequiresAction) {
				o.State = provider.Canceled
			}
		}
	default:
		return out, provider.ErrInvalid
	}
	if err != nil {
		return out, err
	}
	out.ProviderOrder = ref
	if o.State == provider.RequiresAction && j.Buyer && j.Work.Action != ledger.Cancel {
		url, err := w.ApprovalURL(ctx, j.Payment, ref)
		if err != nil {
			return out, err
		}
		out.Action = buyerAction("paypal", "confirm", "approval_url", url)
	}
	return checkoutProviderOutcome(ctx, j, p, o, out)
}

func intentCheckout(ctx context.Context, j CheckoutDispatch, p CheckoutProvider, ref, method string) (provider.Observation, error) {
	var o provider.Observation
	var err error
	gateway, ok := p.(paymentIntentProvider)
	if !ok {
		return o, provider.ErrInvalid
	}
	switch j.Work.Action {
	case ledger.Charge:
		if j.Payment.Provider == "stripe" {
			card, ok := p.(interface {
				Confirm(context.Context, provider.Attempt, string, string, string) error
			})
			if !ok || method == "" {
				return o, provider.ErrInvalid
			}
			if err = card.Confirm(ctx, j.Payment, ref, j.Work.Command.ID, method); err != nil {
				return o, err
			}
		}
		o, err = gateway.Lookup(ctx, j.Payment, ref)
	case ledger.ProviderState:
		if ref == "" {
			o, err = gateway.Recover(ctx, j.Payment)
		} else {
			o, err = gateway.Lookup(ctx, j.Payment, ref)
		}
	case ledger.Reconfirm:
		card, ok := p.(cardContinuation)
		if !ok || !j.Buyer {
			return o, provider.ErrInvalid
		}
		original, state, readErr := card.AttachedMethod(ctx, j.Payment, ref)
		if readErr != nil || state != provider.AwaitingConfirmation || ledger.CheckoutTenderDigest(original) != j.Frozen.TenderDigest {
			return o, provider.ErrMismatch
		}
		if err = card.Reconfirm(ctx, j.Payment, ref, j.Work.Command.ID, original); err != nil {
			return o, err
		}
		o, err = gateway.Lookup(ctx, j.Payment, ref)
	case ledger.Cancel:
		if ref == "" {
			o, err = gateway.Recover(ctx, j.Payment)
			if err != nil {
				return o, err
			}
			ref = o.Reference
		}
		if err = gateway.Cancel(ctx, j.Payment, ref, j.Work.Command.ID); err != nil {
			return o, err
		}
		o, err = gateway.Lookup(ctx, j.Payment, ref)
	default:
		return o, provider.ErrInvalid
	}
	return o, err
}

func checkoutProviderOutcome(ctx context.Context, j CheckoutDispatch, p CheckoutProvider, o provider.Observation, out CheckoutObservation) (CheckoutObservation, error) {
	out.Command = j.Work.Command.ID
	if o.State == provider.AwaitingMethod && j.Payment.Provider == "stripe" {
		reader, ok := p.(interface {
			DeclinedMethod(context.Context, provider.Attempt, string) (string, error)
		})
		if !ok {
			return out, provider.ErrInvalid
		}
		method, err := reader.DeclinedMethod(ctx, j.Payment, o.Reference)
		if err != nil {
			return out, err
		}
		if method != "" {
			if ledger.CheckoutTenderDigest(method) != j.Frozen.TenderDigest {
				return out, provider.ErrMismatch
			}
			o.State = provider.Failed
			out.DefinitiveDecline = true
		}
	}
	out.Provider = &o
	switch o.State {
	case provider.Captured:
		out.Funds = ledger.PaymentCaptured
	case provider.Canceled:
		out.Funds = ledger.PaymentCancelled
	case provider.Failed:
		out.Funds = ledger.Declined
	case provider.Processing:
		out.Funds = ledger.PaymentProcessing
	case provider.WalletApproved:
		out.Funds = ledger.BuyerApproved
	case provider.RequiresAction, provider.AwaitingConfirmation, provider.AwaitingMethod:
		out.Funds = ledger.ActionRequired
		if j.Payment.Provider == "stripe" && o.State != provider.AwaitingMethod {
			card, ok := p.(cardContinuation)
			if !ok {
				return out, provider.ErrInvalid
			}
			original, state, err := card.AttachedMethod(ctx, j.Payment, o.Reference)
			if err != nil || state != o.State || ledger.CheckoutTenderDigest(original) != j.Frozen.TenderDigest {
				return out, provider.ErrMismatch
			}
			if state == provider.AwaitingConfirmation {
				out.Funds = ledger.CardConfirmation
			} else {
				out.Funds = ledger.CardChallenge
				if j.Buyer {
					secret, err := card.Challenge(ctx, j.Payment, o.Reference, original)
					if err != nil {
						return out, err
					}
					out.Action = buyerAction("stripe", "confirm", "client_secret", secret)
				}
			}
		}
		if j.Buyer && j.Payment.Provider == "mollie" && o.State == provider.RequiresAction {
			host, ok := p.(interface {
				CheckoutURL(context.Context, provider.Attempt, string) (string, error)
			})
			if !ok {
				return out, provider.ErrInvalid
			}
			url, err := host.CheckoutURL(ctx, j.Payment, o.Reference)
			if err != nil {
				return out, err
			}
			out.Action = buyerAction("mollie", "redirect", "url", url)
		}
	default:
		return out, provider.ErrUnknown
	}
	return out, nil
}

func buyerAction(provider, kind, key, value string) *ledger.BuyerAction {
	return &ledger.BuyerAction{Type: kind, Provider: provider, Data: map[string]string{key: value}}
}

// NativeCheckoutCommand is what Jobs executes against the native order and its
// stock after the authenticated work claim. Jobs reads the units to hold or deduct
// from the order's own fulfillment plan. It carries no provider credential.
func NativeCheckoutCommand(j CheckoutDispatch) (checkoutwire.CheckoutProjection, error) {
	if j.Store == uuid.Nil || uuid.Validate(j.Work.Command.ID) != nil {
		return checkoutwire.CheckoutProjection{}, ErrCheckoutConflict
	}
	p := checkoutwire.CheckoutProjection{Review: j.Review, Generation: j.Generation, Store: j.Store.String(), Checkout: j.Checkout, Command: j.Work.Command.ID, Operation: string(j.Work.Command.Operation), ReadOnly: j.Work.Action == ledger.WooState, Revision: j.Revision, Attempt: j.Attempt, Order: j.NativeOrder, Version: j.NativeVersion, Quote: j.Frozen.Quote, Fingerprint: j.Frozen.Fingerprint, Expires: j.Frozen.Expires.UTC().Truncate(time.Second), Reference: j.Reference}
	if j.Work.Command.Operation == ledger.Renew {
		p.Expires = j.CommandCreated.UTC().Truncate(time.Second).Add(15 * time.Minute)
	}
	return p, nil
}

func NativeCheckoutObservation(w checkoutwire.CheckoutWitness) (CheckoutObservation, error) {
	if w.Refused {
		return CheckoutObservation{Command: w.Command, Order: w.Order, Version: w.Version, Refused: true}, nil
	}
	var holds ledger.Holds
	for _, reason := range w.Holds {
		var h ledger.Holds
		switch reason {
		case "stock_shortfall":
			h = ledger.StockShortfall
		case "unconfirmed_transfer":
			h = ledger.UnconfirmedTransfer
		case "manual_review":
			h = ledger.ManualReview
		case "dispute":
			h = ledger.Dispute
		default:
			return CheckoutObservation{}, ErrCheckoutConflict
		}
		if holds&h != 0 {
			return CheckoutObservation{}, ErrCheckoutConflict
		}
		holds |= h
	}
	n := ledger.Native{Stock: ledger.Stock(w.Stock), Woo: ledger.Projection(w.Projection), PaidMarker: w.Paid, Holds: holds, Renewed: w.Renewed}
	if n.Stock == ledger.Reserved {
		if w.Until.IsZero() {
			return CheckoutObservation{}, ErrCheckoutConflict
		}
		n.Until = w.Until
		n.RenewAt = w.Until.Add(-time.Minute)
	}
	return CheckoutObservation{Command: w.Command, LineIDs: w.OriginalLines, DisplayNumber: w.DisplayNumber, PrivateOrderKey: w.PrivateOrderKey, Order: w.Order, Version: w.Version, Native: &n}, nil
}
