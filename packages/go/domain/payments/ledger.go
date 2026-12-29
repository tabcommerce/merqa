// Package payments decides work for a single immutable, source-bound attempt.
// It consumes verified provider reads and native Woo facts, never browser returns
// or webhook payloads. All clocks passed to it are the platform PG clock.
package payments

import (
	"errors"
	"time"
)

type Funds string
type Stock string
type Projection string
type Eligibility string
type Method string
type Operation string
type ProviderOutcome string
type Holds uint8

const (
	Dispute Holds = 1 << iota
	ManualReview
	UnconfirmedTransfer
	StockShortfall
)

const (
	Unpaid            Funds = "unpaid"
	RequiresAction    Funds = "requires_action"
	Processing        Funds = "processing"
	Captured          Funds = "captured"
	Failed            Funds = "failed"
	Cancelled         Funds = "cancelled"
	PartiallyRefunded Funds = "partially_refunded"
	Refunded          Funds = "refunded"

	NoStock   Stock = "none"
	Reserved  Stock = "reserved"
	Deducted  Stock = "deducted"
	Released  Stock = "released"
	Shortfall Stock = "stock_shortfall"

	Absent          Projection = "absent"
	Draft           Projection = "checkout-draft"
	Pending         Projection = "pending"
	OnHold          Projection = "on-hold"
	Paid            Projection = "paid"
	DepositReceived Projection = "deposit_received"
	WooFailed       Projection = "failed"
	WooCancelled    Projection = "cancelled"
	Mismatch        Projection = "mismatch"

	Blocked  Eligibility = "shipping_blocked"
	Eligible Eligibility = "eligible"
	Online   Method      = "online"
	PayPal   Method      = "paypal"

	Prepare        Operation = "prepare"
	Charge         Operation = "charge"
	SettleAccepted Operation = "settle_accepted"
	SettleFailed   Operation = "settle_failed"
	SettlePaid     Operation = "settle_paid"
	ProviderState  Operation = "provider_state"
	WooState       Operation = "woo_state"
	Done           Operation = "done"
	Review         Operation = "merchant_review"
	Renew          Operation = "renew"
	Cancel         Operation = "cancel"
	Release        Operation = "release"
	Capture        Operation = "capture"
	Reconfirm      Operation = "reconfirm"

	CardChallenge          ProviderOutcome = "card_challenge"
	CardConfirmation       ProviderOutcome = "card_confirmation"
	TransferAccepted       ProviderOutcome = "transfer_accepted"
	Declined               ProviderOutcome = "declined"
	PaymentCaptured        ProviderOutcome = "captured"
	PaymentCancelled       ProviderOutcome = "cancelled"
	ActionRequired         ProviderOutcome = "requires_action"
	PaymentProcessing      ProviderOutcome = "processing"
	BuyerApproved          ProviderOutcome = "buyer_approved"
	PartialRefundConfirmed ProviderOutcome = "partially_refunded"
	FullRefundConfirmed    ProviderOutcome = "refunded"
)

// Source identifies the original Woo installation AND its generation, not a URL.
type Attempt struct {
	Store, Checkout, Source string
	Revision, ID            uint64
	Method                  Method
	ExpiresAt               time.Time
}

// Command refers to an immutable journal entry. Digest binds its semantic
// payload (including provider/connection/reference or native expected version).
type Command struct {
	Attempt         Attempt
	Operation       Operation
	ID, Digest      string
	ExpectedVersion uint64 // local ledger version at creation, not the Woo version
}

type Work struct {
	Command Command
	Action  Operation
	Version uint64
	Until   time.Time
}

// same compares instants, not time.Time representations: a value read back
// from PostgreSQL has another location and no monotonic reading.
func (a Attempt) same(b Attempt) bool {
	at, bt := a.ExpiresAt, b.ExpiresAt
	a.ExpiresAt, b.ExpiresAt = time.Time{}, time.Time{}
	return a == b && at.Equal(bt)
}

func (c Command) same(d Command) bool {
	ca, da := c.Attempt, d.Attempt
	c.Attempt, d.Attempt = Attempt{}, Attempt{}
	return c == d && ca.same(da)
}

func (w Work) same(v Work) bool {
	return w.Action == v.Action && w.Version == v.Version && w.Until.Equal(v.Until) && w.Command.same(v.Command)
}

// Native is a complete verified observation; PaidMarker is not a Woo status.
// RenewAt and Until express the conservative native guarantee in PG time.
type Native struct {
	Stock          Stock
	Woo            Projection
	Holds          Holds
	PaidMarker     bool
	Renewed        bool // successful native renew receipt, not merely an existing hold
	RenewAt, Until time.Time
}

func (n Native) confirms(op Operation) bool {
	switch op {
	case Prepare:
		return n.Stock == Reserved && n.Woo == Pending
	case Renew:
		return n.Renewed && n.Stock == Reserved && n.Woo == Pending
	case SettlePaid:
		return n.Stock == Deducted && (n.Woo == Paid && n.PaidMarker || n.Woo == DepositReceived && !n.PaidMarker)
	case SettleAccepted:
		return n.Stock == Deducted && n.Woo == OnHold
	case SettleFailed:
		return n.Stock == Released && n.Woo == WooFailed
	case Release:
		return n.Stock == Released && n.Woo == WooCancelled
	default:
		return false
	}
}

type Axes struct {
	Funds       Funds
	Stock       Stock
	Woo         Projection
	Eligibility Eligibility
	Holds       Holds
}

type Ledger struct {
	attempt                        Attempt
	version                        uint64
	funds                          Funds
	native                         Native
	holds                          Holds
	accepted                       bool
	approved, renewed              bool
	captureAcknowledged            bool
	challenged, needsConfirmation  bool
	projected                      Operation // last confirmed deduction: SettleAccepted or SettlePaid
	providerReadDue                bool      // yield to funds reconciliation after a failed renewal or unresolved native read
	cancelOpen                     bool      // the provider answered the last cancel with the attempt still awaiting the buyer
	work                           Work
	providerPending, nativePending Command
	providerRetry, nativeRetry     Command
}

var ErrConflict = errors.New("payment command or observation conflicts with attempt")

func New(a Attempt) (Ledger, error) {
	if a.Store == "" || a.Checkout == "" || a.Source == "" || a.Revision == 0 || a.ID == 0 || a.ExpiresAt.IsZero() || (a.Method != Online && a.Method != PayPal) {
		return Ledger{}, ErrConflict
	}
	return Ledger{attempt: a, funds: Unpaid, native: Native{Stock: NoStock, Woo: Absent}}, nil
}

func (l Ledger) Attempt() Attempt { return l.attempt }
func (l Ledger) Version() uint64  { return l.version }

func (l Ledger) Axes() Axes {
	e := Blocked
	holds := l.holds | l.native.Holds
	if l.accepted {
		holds |= UnconfirmedTransfer
	}
	if l.native.Stock == Shortfall {
		holds |= StockShortfall
	}
	if holds == 0 && l.funds == Captured && l.native.Woo == Paid && l.native.confirms(SettlePaid) {
		e = Eligible
	}
	return Axes{l.funds, l.native.Stock, l.native.Woo, e, holds}
}

// ObserveHold applies one verified dispute or authorized merchant decision.
// It fences in-flight results without discarding their unresolved commands.
func (l *Ledger) ObserveHold(a Attempt, version uint64, reason Holds, add bool) error {
	if !a.same(l.attempt) || version != l.version {
		return ErrConflict
	}
	switch reason {
	case ManualReview, Dispute, StockShortfall, UnconfirmedTransfer:
	default:
		return ErrConflict
	}
	if add {
		l.holds |= reason
	} else {
		l.holds &^= reason
	}
	l.version++
	l.work = Work{}
	return nil
}

func (l Ledger) Next(now time.Time) Operation {
	inFlight := l.funds == Processing || l.funds == RequiresAction || (l.providerPending.Operation == Charge && l.funds == Unpaid)
	if inFlight && l.providerReadDue {
		return ProviderState
	}
	if l.nativePending.ID != "" {
		return WooState
	}
	// An attempt still waiting for the shopper at its expiry is abandoned. Ask
	// the provider to cancel before the hold is renewed again: a renewal that
	// keeps failing must not postpone this forever. Only a confirmed
	// cancellation releases; while the answer is unknown the hold is renewed.
	// Money already moving (processing, an accepted transfer) is never cancelled here.
	// A provider that answered the cancel with the attempt still open (a payment
	// it will only expire itself) can still take the buyer's money: a due renewal
	// goes first once, then the cancel is asked again.
	renewDue := l.native.Stock == Reserved && l.native.Woo != Mismatch && !now.Before(l.native.RenewAt)
	if l.funds == RequiresAction && !l.accepted && l.providerPending.ID == "" && !now.Before(l.attempt.ExpiresAt) && !(l.cancelOpen && renewDue) {
		return Cancel
	}
	if l.native.Stock == Shortfall || l.native.Woo == Mismatch {
		if inFlight || l.providerPending.ID != "" {
			return ProviderState // quarantine the native write, not the payment lookup
		}
		return Review
	}
	if l.native.Stock == Reserved && !now.Before(l.native.RenewAt) && inFlight && !l.accepted {
		return Renew
	}
	if l.providerPending.ID != "" {
		return ProviderState
	}
	switch l.funds {
	case PartiallyRefunded, Refunded:
		return Done
	case Captured:
		if l.native.confirms(SettlePaid) {
			return Done
		}
		return SettlePaid
	case Failed:
		if l.native.confirms(SettleFailed) {
			return Done
		}
		return SettleFailed
	case Cancelled:
		// Nothing was prepared, so there is no order or hold to release.
		if l.native.confirms(Release) || (l.native.Woo == Absent && l.native.Stock == NoStock) {
			return Done
		}
		return Release
	case Processing, RequiresAction:
		if l.needsConfirmation && l.native.Stock == Reserved && l.native.Woo == Pending && now.Before(l.attempt.ExpiresAt) {
			return Reconfirm
		}
		if l.approved {
			if !l.renewed || l.native.Stock != Reserved || l.native.Woo != Pending || !now.Before(l.native.RenewAt) {
				return Renew
			}
			return Capture
		}
		if l.accepted && !l.native.confirms(SettleAccepted) {
			return SettleAccepted
		}
		return ProviderState
	default:
		if !now.Before(l.attempt.ExpiresAt) {
			return Cancel
		}
		if l.native.Stock == Reserved && l.native.Woo == Pending {
			if !now.Before(l.native.RenewAt) {
				return Renew
			}
			return Charge
		}
		return Prepare
	}
}

// Claim is committed before doing I/O. Persist with a compare-and-swap on the
// previous Version; commits of observations require the same serialization.
func (l *Ledger) Claim(c Command, now, until time.Time) (Work, error) {
	if l.attempt.ID == 0 || !c.Attempt.same(l.attempt) || c.ID == "" || c.Digest == "" || !until.After(now) || (!l.work.Until.IsZero() && now.Before(l.work.Until)) {
		return Work{}, ErrConflict
	}
	pending, retry, lookup := l.slot(c.Operation)
	action := c.Operation
	if pending.ID != "" {
		if !pending.same(c) {
			return Work{}, ErrConflict
		}
		action = lookup
	} else {
		if c.ExpectedVersion != l.version && !c.same(*retry) {
			return Work{}, ErrConflict
		}
		if action == Done || action == Review || (action != l.Next(now) && action != ProviderState && action != WooState) {
			return Work{}, ErrConflict
		}
	}
	if action == retry.Operation && !c.same(*retry) {
		return Work{}, ErrConflict
	}
	if action == Charge || action == Capture || action == Reconfirm {
		if until.After(l.native.RenewAt) {
			until = l.native.RenewAt
		}
		if until.After(l.attempt.ExpiresAt) {
			until = l.attempt.ExpiresAt
		}
	}
	if action == Capture {
		l.renewed = false
	}
	// Rotate on claim so a lost reply (or a lost worker) cannot monopolize
	// recovery. Neither read resolves the other authority's journal entry.
	if l.nativePending.ID != "" {
		switch action {
		case WooState:
			l.providerReadDue = true
		case ProviderState:
			l.providerReadDue = false
		}
	}
	*pending = c
	l.version++
	l.work = Work{c, action, l.version, until}
	return l.work, nil
}

func (l *Ledger) slot(op Operation) (*Command, *Command, Operation) {
	switch op {
	case Charge, Capture, Reconfirm, Cancel, ProviderState:
		return &l.providerPending, &l.providerRetry, ProviderState
	default:
		return &l.nativePending, &l.nativeRetry, WooState
	}
}

// Unknown includes timeout, unavailable status/state and unproven not-found.
// Keep the journal identity; the next worker may look up but cannot redispatch.
func (l *Ledger) Unknown(w Work, now time.Time) error {
	if !l.current(w, now) {
		return ErrConflict
	}
	l.version++
	l.work = Work{}
	return nil
}

// NotApplied requires conclusive authority that the original mutation had no
// effect and cannot complete later. A timeout or ordinary 404 is Unknown.
func (l *Ledger) NotApplied(w Work, now time.Time) error {
	_, retry, lookup := l.slot(w.Command.Operation)
	if !l.current(w, now) || w.Action != lookup || w.Command.Operation == lookup {
		return ErrConflict
	}
	l.complete()
	*retry = w.Command
	if w.Command.Operation == Renew {
		l.providerReadDue = true
		l.cancelOpen = false // as after an observed renewal: it had its turn
	}
	return nil
}

func (l Ledger) current(w Work, now time.Time) bool {
	return w.same(l.work) && w.Version == l.version && now.Before(w.Until)
}

func (l *Ledger) complete() {
	pending, retry, _ := l.slot(l.work.Command.Operation)
	if retry.same(*pending) {
		*retry = Command{}
	}
	*pending = Command{}
	l.version++
	l.work = Work{}
}

// ObserveProvider takes the authoritative result bound to this original command.
func (l *Ledger) ObserveProvider(w Work, f ProviderOutcome, now time.Time) error {
	if !l.current(w, now) || (w.Action != Charge && w.Action != Capture && w.Action != Reconfirm && w.Action != Cancel && w.Action != ProviderState) {
		return ErrConflict
	}
	switch l.funds {
	case Failed:
		if f != Declined && f != PaymentCaptured {
			return ErrConflict
		}
	case Cancelled:
		if f != PaymentCancelled && f != PaymentCaptured {
			return ErrConflict
		}
	case Captured:
		if f != PaymentCaptured && f != PartialRefundConfirmed && f != FullRefundConfirmed {
			return ErrConflict
		}
	case PartiallyRefunded:
		if f != PartialRefundConfirmed && f != FullRefundConfirmed {
			return ErrConflict
		}
	case Refunded:
		if f != FullRefundConfirmed {
			return ErrConflict
		}
	}
	switch f {
	case PartialRefundConfirmed, FullRefundConfirmed:
		if l.funds != Captured && l.funds != PartiallyRefunded && l.funds != Refunded {
			return ErrConflict
		}
		l.funds = Funds(f)
	case TransferAccepted:
		l.funds = Processing
		l.accepted = true
	case BuyerApproved:
		// An accepted transfer is exempt from the expiry cancel; approval on top
		// of it would leave a capture claimable after the TTL.
		if l.attempt.Method != PayPal || l.accepted || w.Command.Operation == Capture || l.captureAcknowledged {
			return ErrConflict
		}
		l.funds = RequiresAction
		l.renewed = false
	case CardChallenge:
		if l.attempt.Method != Online {
			return ErrConflict
		}
		l.challenged = true
		l.funds = RequiresAction
	case CardConfirmation:
		if !l.challenged || l.attempt.Method != Online || w.Command.Operation == Reconfirm {
			return ErrConflict
		}
		l.funds = RequiresAction
	case ActionRequired:
		l.funds = RequiresAction
	case PaymentProcessing:
		l.funds = Processing
	case PaymentCancelled:
		l.funds = Cancelled
		l.accepted = false
	case Declined:
		l.funds = Failed
		l.accepted = false
	case PaymentCaptured:
		l.funds = Captured
		l.accepted = false
	default:
		return ErrConflict
	}
	l.needsConfirmation = f == CardConfirmation
	l.approved = f == BuyerApproved
	l.providerReadDue = false
	if w.Command.Operation == Capture {
		l.captureAcknowledged = true
	}
	if w.Command.Operation == Cancel {
		l.cancelOpen = l.funds == RequiresAction
	}
	l.complete()
	return nil
}

func (l *Ledger) ObserveNative(w Work, n Native, now time.Time) error {
	if !l.current(w, now) {
		return ErrConflict
	}
	switch w.Action {
	case Prepare, Renew, Release, WooState, SettlePaid, SettleAccepted, SettleFailed:
	default:
		return ErrConflict
	}
	switch n.Stock {
	case NoStock, Reserved, Deducted, Released, Shortfall:
	default:
		return ErrConflict
	}
	switch n.Woo {
	case Absent, Draft, Pending, OnHold, Paid, DepositReceived, WooCancelled, WooFailed, Mismatch:
	default:
		return ErrConflict
	}
	if n.Stock == Reserved && (n.RenewAt.IsZero() || !n.Until.After(n.RenewAt)) {
		return ErrConflict
	}
	if n.Woo == Absent && w.Command.Operation != WooState {
		return l.Unknown(w, now)
	}
	if n.Woo == DepositReceived && (n.PaidMarker || w.Command.Operation != SettlePaid || l.funds != Captured) {
		return ErrConflict
	}
	if n.Woo == Paid || n.PaidMarker {
		if l.funds != Captured && l.funds != PartiallyRefunded && l.funds != Refunded {
			n.Woo = Mismatch
		}
	}
	// A deleted order or a changed paid projection is a discrepancy, not an
	// instruction to recreate the order or repeat payment_complete.
	if w.Command.Operation == WooState && ((n.Woo == Absent && l.native.Woo != Absent) || (l.native.Woo == Paid && (n.Woo != Paid || !n.PaidMarker))) {
		n.Woo = Mismatch
	}
	switch {
	case l.funds == Captured && n.confirms(SettlePaid):
		l.projected = SettlePaid
	case l.accepted && n.confirms(SettleAccepted):
		l.projected = SettleAccepted
	case l.funds == Failed && n.confirms(SettleFailed), l.funds == Cancelled && n.confirms(Release):
		l.projected = "" // confirmed restoration supersedes the original deduction
	case l.funds == Failed && w.Command.Operation == SettleFailed, l.funds == Cancelled && w.Command.Operation == Release:
		// The original restoration may be partial; reconcile its own markers below.
	case l.projected != "" && !n.confirms(l.projected) && l.funds != PartiallyRefunded && l.funds != Refunded:
		n.Woo = Mismatch
	}
	l.renewed = false
	if w.Command.Operation == Renew {
		l.cancelOpen = false // the renewal had its turn, whatever it achieved
		currentHold := n.confirms(Renew) && now.Before(n.RenewAt)
		l.providerReadDue = !currentHold
		l.renewed = l.approved && currentHold
	}
	l.native = n
	if n.Stock == Shortfall {
		l.holds |= StockShortfall
	}
	if n.Woo == Mismatch {
		l.holds |= ManualReview
	}
	if op := w.Command.Operation; op != WooState && n.Woo != Mismatch && n.Stock != Shortfall && !n.confirms(op) && !(op == Renew && w.Action == Renew) {
		return l.Unknown(w, now)
	}
	l.complete()
	return nil
}
