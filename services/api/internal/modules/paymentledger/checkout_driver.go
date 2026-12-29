package paymentledger

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"

	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	ledger "tabcommerce.io/domain/payments"
	provider "tabcommerce.io/platform/payments"
)

type CheckoutKey struct {
	Store             uuid.UUID
	Checkout          string
	Revision, Attempt int64
}
type FrozenCheckout = ledger.FrozenCheckout
type CheckoutDispatch struct {
	renewalClaim      *ledgerdb.PurchasePaymentRow
	releasedWallet    bool
	jobsVerifyKey     ed25519.PublicKey
	retry             *ledger.PurchaseRetry
	renewal           *ledgerdb.PurchaseDispatchesRow
	CaptureNotSent    bool
	Buyer             bool
	RememberReference func(context.Context, string) error
	RenewCapture      func(context.Context) error

	Review         *checkoutwire.CheckoutReview
	CommandCreated time.Time
	CheckoutKey
	Lease                      uuid.UUID
	Work                       ledger.Work
	Frozen                     FrozenCheckout
	Inventory                  json.RawMessage
	Generation                 int64
	Payment                    provider.Attempt
	Reference                  string
	NativeOrder, NativeVersion int64
}

// Authorities only return observations obtained by authenticated reads against
// the supplied installation or provider account. A write response is insufficient.
type CheckoutObservation struct {
	DefinitiveDecline bool                `json:"-"`
	HoldRecovered     bool                `json:"hold_recovered,omitempty"`
	Action            *ledger.BuyerAction `json:"-"`

	DisplayNumber   string `json:"display_number,omitempty"`
	PrivateOrderKey string `json:"private_order_key,omitempty"`
	Refused         bool
	LineIDs         checkoutwire.CheckoutLineIDs `json:"original_line_ids,omitempty"`
	OriginalLines   map[string]Allocation        `json:"original_lines,omitempty"`
	Command         string
	Provider        *provider.Observation
	Funds           ledger.ProviderOutcome
	Native          *ledger.Native
	Order, Version  int64
	ProviderOrder   string
}
type CheckoutAuthority func(context.Context, CheckoutDispatch) (CheckoutObservation, error)

type CheckoutDriver struct {
	JobsVerifyKey    ed25519.PublicKey
	Retry            *ledger.PurchaseRetry
	renewal          *ledgerdb.PurchaseDispatchesRow
	Admission        ledger.CheckoutAdmission
	AdmissionExpires time.Time
	servicing        bool
	serviceVersion   int64
	resume           bool
	buyerAction      **ledger.BuyerAction
	DB               *pgxpool.Pool
	Native, Provider CheckoutAuthority
}

var checkoutMoney = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,3})?$`)
var nativeDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

func validFrozen(f FrozenCheckout, provider string) bool {
	if part := f.Quote.PaymentPart; part != "" && (provider != "stripe" || part != "deposit" && part != "balance") {
		return false
	}
	if !nativeDigest.MatchString(f.Fingerprint) || !checkoutMoney.MatchString(f.Quote.Totals["total"]) || (f.Scale != 0 && f.Scale != 2 && f.Scale != 3) || len(f.Quote.Items) == 0 || len(f.Quote.Items) > 128 ||
		f.Issued.IsZero() || !f.Expires.After(f.Issued) || f.Expires.After(f.Issued.Add(15*time.Minute)) || len(f.Quote.Currency) != 3 || strings.Trim(f.Quote.Currency, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" ||
		(f.Quote.PaymentMethod != "merqa_"+provider && f.Quote.PaymentMethod != provider) {
		return false
	}
	whole, frac, _ := strings.Cut(f.Quote.Totals["total"], ".")
	if len(frac) > f.Scale {
		return false
	}
	minor, err := strconv.ParseInt(whole+frac+strings.Repeat("0", f.Scale-len(frac)), 10, 64)
	return err == nil && minor == f.Minor && minor > 0
}
func (key CheckoutKey) lock(ctx context.Context, q *ledgerdb.Queries) (ledgerdb.LockCheckoutAttemptRow, ledger.Ledger, FrozenCheckout, error) {
	row, err := q.LockCheckoutAttempt(ctx, ledgerdb.LockCheckoutAttemptParams{CheckoutID: key.Checkout, QuoteRevision: key.Revision, AttemptID: key.Attempt})
	var l ledger.Ledger
	var f FrozenCheckout
	if err != nil {
		return row, l, f, err
	}
	if row.Identity != key.Store || json.Unmarshal(row.FrozenQuote, &f) != nil || !validFrozen(f, row.Provider) {
		return row, l, f, ErrCheckoutConflict
	}
	method := ledger.Online
	if row.Provider == "paypal" {
		method = ledger.PayPal
	}
	a := ledger.Attempt{Store: row.Identity.String(), Checkout: key.Checkout, ID: uint64(key.Attempt), Revision: uint64(key.Revision), Source: fmt.Sprintf("%s:%d", row.Source, row.Generation), Method: method, ExpiresAt: f.Expires}
	if row.Version == 1 && row.LedgerCheckpoint == nil {
		l, err = ledger.New(a)
	} else {
		l, err = ledger.Restore(a, row.LedgerCheckpoint)
	}
	axes := l.Axes()
	if err != nil || l.Version()+1 != uint64(row.Version) || row.Funds != string(axes.Funds) || row.Stock != string(axes.Stock) || row.Projection != string(axes.Woo) || row.Eligibility != string(axes.Eligibility) {
		return row, l, f, ErrCheckoutConflict
	}
	return row, l, f, nil
}

func single(n int64, err error) error {
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrCheckoutConflict
	}
	return nil
}

func saveCheckout(ctx context.Context, q *ledgerdb.Queries, r ledgerdb.LockCheckoutAttemptRow, l ledger.Ledger, ref string, order, version int64) error {
	raw, err := l.Checkpoint()
	if err != nil {
		return err
	}
	a := l.Axes()
	return single(q.SaveCheckoutCheckpoint(ctx, ledgerdb.SaveCheckoutCheckpointParams{CheckoutID: r.CheckoutID, QuoteRevision: r.QuoteRevision, AttemptID: r.AttemptID, ExpectedVersion: r.Version, Funds: string(a.Funds), Stock: string(a.Stock), Projection: string(a.Woo), Eligibility: string(a.Eligibility), Checkpoint: raw,
		ProviderRef: pgtype.Text{String: ref, Valid: ref != ""}, WooOrderID: pgtype.Int8{Int64: order, Valid: order > 0}, OrderVersion: pgtype.Int8{Int64: version, Valid: version > 0}}))
}

func (d CheckoutDriver) claim(ctx context.Context, key CheckoutKey) (out CheckoutDispatch, axes ledger.Axes, err error) {
	var stalePolicy bool
	var renewalClaim *ledgerdb.PurchasePaymentRow
	err = pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
		q := ledgerdb.New(tx)
		r, l, f, err := key.lock(ctx, q)
		if err != nil {
			return err
		}
		clock, err := q.CheckoutClock(ctx)
		if err != nil {
			return err
		}
		axes = l.Axes()
		op := l.Next(clock.Time)
		// Only the servicing scan can reopen a released attempt, and only
		// for a read of its original payment. Fence concurrent sweepers and
		// stale selections at the same row lock used to journal the read.
		if axes.Stock == ledger.Released && (axes.Funds == ledger.Cancelled || axes.Funds == ledger.Failed) && (op == ledger.Done || op == ledger.ProviderState) {
			if !d.servicing || d.serviceVersion != r.Version || !r.ProviderRef.Valid || !r.WooOrderID.Valid {
				return nil
			}
			op = ledger.ProviderState
		}
		if op == ledger.Charge && r.Funds == string(ledger.Unpaid) && !r.ProviderRef.Valid {
			err := currentCheckoutPolicy(ctx, q, key)
			if err != nil && !errors.Is(err, ledger.ErrCheckoutPolicyChanged) {
				return err
			}
			stalePolicy = errors.Is(err, ledger.ErrCheckoutPolicyChanged)
			// Cancellation can commit while the native reservation is in
			// flight. Retire an unsent charge through the normal release path.
			if !stalePolicy && d.renewal != nil {
				p, err := q.PurchasePayment(ctx, key.Checkout)
				if err != nil {
					return err
				}
				stalePolicy = !pendingRenewalCurrent(p) || !sameRenewal(p, d.renewal)
				renewalClaim = &p
			}
		}
		if (stalePolicy || op == ledger.Cancel) && r.Funds == string(ledger.Unpaid) && !r.ProviderRef.Valid {
			sent, err := q.CheckoutFinancialDispatchExists(ctx, ledgerdb.CheckoutFinancialDispatchExistsParams{CheckoutID: key.Checkout, QuoteRevision: key.Revision, AttemptID: key.Attempt})
			if err != nil {
				return err
			}
			if !sent {
				retire := l.ExpireUncharged
				reason := "expire-without-provider-dispatch/"
				if stalePolicy {
					retire = l.RefuseUncharged
					reason = "changed-policy-without-provider-dispatch/"
				}
				if err := retire(clock.Time); err != nil {
					return err
				}
				id := uuid.New()
				hash := sha256.Sum256([]byte(reason + id.String()))
				if err := single(q.JournalCheckoutAction(ctx, ledgerdb.JournalCheckoutActionParams{CheckoutID: key.Checkout, QuoteRevision: key.Revision, AttemptID: key.Attempt, CommandID: id, SemanticDigest: hash[:], ExpectedVersion: r.Version, Operation: "cancel"})); err != nil {
					return err
				}
				lease := pgtype.UUID{Bytes: uuid.New(), Valid: true}
				if err := single(q.LeaseCheckoutAction(ctx, ledgerdb.LeaseCheckoutActionParams{CheckoutID: key.Checkout, QuoteRevision: key.Revision, AttemptID: key.Attempt, CommandID: id, SemanticDigest: hash[:], LeaseID: lease, LeaseUntil: pgtype.Timestamptz{Time: clock.Time.Add(30 * time.Second), Valid: true}})); err != nil {
					return err
				}
				if err := single(q.FinishCheckoutAction(ctx, ledgerdb.FinishCheckoutActionParams{CheckoutID: key.Checkout, QuoteRevision: key.Revision, AttemptID: key.Attempt, CommandID: id, LeaseID: lease, State: "completed"})); err != nil {
					return err
				}
				axes = l.Axes()
				if err := saveCheckout(ctx, q, r, l, "", 0, 0); err != nil {
					return err
				}
				return syncPurchase(ctx, q, key, f, axes, false)
			}
		}
		if stalePolicy {
			return ledger.ErrCheckoutPolicyChanged
		}
		if d.buyerAction != nil && !d.resume && (op == ledger.Capture || op == ledger.Reconfirm) {
			return nil
		}
		if op == ledger.Done || op == ledger.Review || d.resume && (op == ledger.Prepare || op == ledger.Charge) || d.servicing && (op == ledger.Prepare || op == ledger.Charge || op == ledger.Capture || op == ledger.Reconfirm) {
			return nil
		}
		c, original := l.OriginalCommand(op)
		var id uuid.UUID
		var digest []byte
		if original {
			id, err = uuid.Parse(c.ID)
			if err != nil {
				return err
			}
			digest, err = hex.DecodeString(c.Digest)
			if err != nil {
				return err
			}
		} else {
			first, err := q.CheckoutPrepareIdentity(ctx, ledgerdb.CheckoutPrepareIdentityParams{CheckoutID: key.Checkout, QuoteRevision: key.Revision, AttemptID: key.Attempt})
			if err != nil {
				return err
			}
			id, digest = first.CommandID, first.SemanticDigest
			if op != ledger.Prepare {
				id = uuid.New()
				payload, _ := json.Marshal([]any{first.CommandID, hex.EncodeToString(first.SemanticDigest), id, op, r.Version, r.ProviderRef.String, r.WooOrderID.Int64, r.OrderVersion.Int64})
				hash := sha256.Sum256(payload)
				digest = hash[:]
				if err := single(q.JournalCheckoutAction(ctx, ledgerdb.JournalCheckoutActionParams{CheckoutID: key.Checkout, QuoteRevision: key.Revision, AttemptID: key.Attempt, CommandID: id, SemanticDigest: digest, Operation: string(op), ExpectedVersion: r.Version})); err != nil {
					return err
				}
			}
			c = ledger.Command{Attempt: l.Attempt(), Operation: op, ID: id.String(), Digest: hex.EncodeToString(digest), ExpectedVersion: l.Version()}
		}
		work, err := l.Claim(c, clock.Time, clock.Time.Add(30*time.Second))
		if err != nil || !work.Until.After(clock.Time) {
			return ErrCheckoutConflict
		}
		lease := uuid.New()
		if err := single(q.LeaseCheckoutAction(ctx, ledgerdb.LeaseCheckoutActionParams{CheckoutID: key.Checkout, QuoteRevision: key.Revision, AttemptID: key.Attempt, CommandID: id, SemanticDigest: digest, LeaseID: pgtype.UUID{Bytes: lease, Valid: true}, LeaseUntil: pgtype.Timestamptz{Time: work.Until, Valid: true}})); err != nil {
			return err
		}
		if work.Action == ledger.Charge || work.Action == ledger.Capture || work.Action == ledger.Reconfirm {
			if err := d.admitFinancial(ctx, q, key, id, r.Mode, clock.Time, false); err != nil {
				return err
			}
		}
		if err = saveCheckout(ctx, q, r, l, "", 0, 0); err != nil {
			return err
		}
		created, err := q.CheckoutCommandCreated(ctx, ledgerdb.CheckoutCommandCreatedParams{CheckoutID: key.Checkout, QuoteRevision: key.Revision, AttemptID: key.Attempt, CommandID: id})
		if err != nil {
			return err
		}
		reference := r.ProviderRef.String
		if r.Provider == "paypal" && r.Funds == string(ledger.Captured) && isProviderAction(op) {
			reference, err = q.CheckoutWalletParent(ctx, ledgerdb.CheckoutWalletParentParams{CheckoutID: key.Checkout, QuoteRevision: key.Revision, AttemptID: key.Attempt, PaymentReference: r.ProviderRef.String})
			if err != nil {
				return err
			}
		}
		out = CheckoutDispatch{
			releasedWallet: r.Provider == "paypal" && axes.Stock == ledger.Released && axes.Funds == ledger.Cancelled,
			renewalClaim:   renewalClaim, jobsVerifyKey: d.JobsVerifyKey, retry: d.Retry, renewal: d.renewal, Buyer: d.buyerAction != nil, CommandCreated: created.Time, CheckoutKey: key, Lease: lease, Work: work, Frozen: f, Inventory: r.InventoryIdentity, Generation: r.Generation, NativeOrder: r.WooOrderID.Int64, NativeVersion: r.OrderVersion.Int64, Reference: reference,
			Payment: provider.Attempt{Merchant: provider.Merchant{Store: r.Identity.String(), Source: r.Source, Provider: r.Provider, Mode: r.Mode, Account: r.Merchant, Generation: r.ConnectionGeneration}, Checkout: key.Checkout, Revision: key.Revision, Number: key.Attempt, Amount: provider.Money{Minor: f.Minor, Currency: f.Quote.Currency}}}
		return nil
	})
	if err == nil && stalePolicy {
		err = ledger.ErrCheckoutPolicyChanged
	}
	err = d.keepAdmissionDenial(ctx, err)
	return
}

func isProviderAction(op ledger.Operation) bool {
	switch op {
	case ledger.Charge, ledger.Capture, ledger.Reconfirm, ledger.Cancel, ledger.ProviderState:
		return true
	}
	return false
}

// Step performs at most one external operation. An expired or lost lease is
// recovered by looking up its original command, never by repeating its write.
func (d CheckoutDriver) Step(ctx context.Context, key CheckoutKey) (ledger.Axes, error) {
	if d.DB == nil || d.Provider == nil || d.Native == nil {
		return ledger.Axes{}, ErrCheckoutConflict
	}
	job, axes, err := d.claim(ctx, key)
	if err != nil || job.Lease == uuid.Nil {
		return axes, err
	}
	call := d.Native
	isProvider := isProviderAction(job.Work.Action)
	if isProvider {
		call = d.Provider
	}
	ioctx, cancel := context.WithDeadline(ctx, job.Work.Until)
	if job.Work.Action == ledger.Charge {
		job.RememberReference = func(ctx context.Context, ref string) error {
			if len(ref) == 0 || len(ref) > 128 {
				return ErrCheckoutConflict
			}
			return single(ledgerdb.New(d.DB).RememberCheckoutProviderReference(ctx, ledgerdb.RememberCheckoutProviderReferenceParams{
				CheckoutID: key.Checkout, Revision: key.Revision, Attempt: key.Attempt, Version: int64(job.Work.Version) + 1,
				Reference: ref, Command: uuid.MustParse(job.Work.Command.ID), Lease: pgtype.UUID{Bytes: job.Lease, Valid: true},
			}))
		}
	}
	if job.Work.Action == ledger.Capture && job.Payment.Provider == "paypal" {
		job.RenewCapture = func(ctx context.Context) error { _, err := d.walletRenewal(ctx, job, false); return err }
	}
	var observed CheckoutObservation
	var ioErr error
	if job.Payment.Provider == "paypal" && job.Work.Action == ledger.ProviderState && job.Work.Command.Operation == ledger.Capture {
		job.CaptureNotSent, ioErr = d.walletRenewal(ioctx, job, true)
	}
	if ioErr == nil {
		observed, ioErr = call(ioctx, job)
	}
	cancel()
	err = pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
		q := ledgerdb.New(tx)
		r, l, f, err := key.lock(ctx, q)
		if err != nil {
			return err
		}
		clock, err := q.CheckoutClock(ctx)
		if err != nil {
			return err
		}
		finish := ledgerdb.FinishCheckoutActionParams{CheckoutID: key.Checkout, QuoteRevision: key.Revision, AttemptID: key.Attempt, CommandID: uuid.MustParse(job.Work.Command.ID), LeaseID: pgtype.UUID{Bytes: job.Lease, Valid: true}, State: "uncertain"}
		var ref string
		var order, version int64
		if ioErr == nil && observed.Command != job.Work.Command.ID {
			ioErr = ErrCheckoutConflict
		}
		switch {
		case ioErr != nil:
			err = l.Unknown(job.Work, clock.Time)
		case isProvider:
			p := observed.Provider
			binding := job.Reference
			if job.Payment.Provider == "paypal" && observed.ProviderOrder != "" {
				if binding != "" && binding != observed.ProviderOrder {
					return ErrCheckoutConflict
				}
				binding = ""
			}
			if p == nil || observed.Native != nil || p.Reference == "" || p.Amount != job.Payment.Amount || (binding != "" && binding != p.Reference) || !providerMatches(p.State, observed.Funds) {
				return ErrCheckoutConflict
			}
			if job.CaptureNotSent && observed.Funds == ledger.BuyerApproved {
				err = l.NotApplied(job.Work, clock.Time)
			} else {
				err = l.ObserveProvider(job.Work, observed.Funds, clock.Time)
			}
			ref = p.Reference
			if observed.ProviderOrder != "" && observed.Funds != ledger.PaymentCaptured {
				ref = observed.ProviderOrder
			}
			finish.ProviderReceipt, _ = json.Marshal(p)
		default:
			if observed.Native == nil || observed.Provider != nil || observed.Order <= 0 || observed.Version <= 0 || job.NativeOrder != 0 && job.NativeOrder != observed.Order || observed.Version < job.NativeVersion {
				return ErrCheckoutConflict
			}
			if job.Work.Command.Operation == ledger.SettlePaid && observed.Native.Stock == ledger.Deducted &&
				(observed.Native.Woo == ledger.DepositReceived) != (job.Frozen.Quote.PaymentPart == "deposit") {
				return ErrCheckoutConflict
			}
			observed.OriginalLines = nil
			if (job.Work.Command.Operation == ledger.Prepare || job.Work.Command.Operation == ledger.Renew) && observed.Native.Woo == ledger.Pending && observed.Native.Stock == ledger.Reserved {
				observed.OriginalLines, err = checkoutAllocations(job.Frozen, observed.LineIDs)
				if err != nil {
					return err
				}
			}
			err = l.ObserveNative(job.Work, *observed.Native, clock.Time)
			order, version = observed.Order, observed.Version
			finish.WooReceipt, _ = json.Marshal(observed)
		}
		if err != nil {
			return err
		}
		if ioErr == nil {
			if _, pending := l.OriginalCommand(job.Work.Command.Operation); !pending {
				finish.State = "completed"
			}
		}
		if err := single(q.FinishCheckoutAction(ctx, finish)); err != nil {
			return err
		}
		axes = l.Axes()
		if ioErr == nil && finish.State == "completed" {
			if err := publishCheckoutObservation(ctx, q, r, job, observed, axes); err != nil {
				return err
			}
		}
		if err := saveCheckout(ctx, q, r, l, ref, order, version); err != nil {
			return err
		}
		return syncPurchase(ctx, q, key, f, axes, ioErr != nil && isProvider)
	})
	if err == nil {
		err = ioErr
		if err == nil && d.buyerAction != nil && axes.Funds == ledger.RequiresAction {
			*d.buyerAction = observed.Action
		}
	}
	return axes, err
}

func providerMatches(state provider.State, funds ledger.ProviderOutcome) bool {
	switch state {
	case provider.Captured:
		return funds == ledger.PaymentCaptured
	case provider.Canceled:
		return funds == ledger.PaymentCancelled
	case provider.Failed:
		return funds == ledger.Declined
	case provider.Processing:
		return funds == ledger.PaymentProcessing || funds == ledger.TransferAccepted
	case provider.AuthenticationRefused:
		return funds == ledger.CardConfirmation || funds == ledger.CardChallenge
	case provider.AwaitingConfirmation:
		return funds == ledger.CardConfirmation || funds == ledger.ActionRequired
	case provider.RequiresAction:
		return funds == ledger.CardChallenge || funds == ledger.ActionRequired
	case provider.AwaitingMethod:
		return funds == ledger.ActionRequired
	case provider.WalletApproved:
		return funds == ledger.BuyerApproved
	}
	return false
}

func publishCheckoutObservation(ctx context.Context, q *ledgerdb.Queries, r ledgerdb.LockCheckoutAttemptRow, job CheckoutDispatch, ob CheckoutObservation, axes ledger.Axes) error {
	if ob.Provider != nil && (ob.Funds == ledger.PaymentCaptured || ob.DefinitiveDecline && ob.Funds == ledger.Declined) {
		if err := recordAdmissionOutcome(ctx, q, job.CheckoutKey, ob.Funds == ledger.PaymentCaptured); err != nil {
			return err
		}
	}
	var topic string
	order := r.WooOrderID.Int64
	switch {
	case ob.Provider != nil && ob.Funds == ledger.PaymentCaptured && r.Funds != string(ledger.Captured):
		if order <= 0 || !r.OrderVersion.Valid || (r.Provider == "paypal") != (ob.ProviderOrder != "") {
			return ErrCheckoutConflict
		}
		err := single(q.RecordCheckoutCapture(ctx, ledgerdb.RecordCheckoutCaptureParams{CheckoutID: r.CheckoutID, QuoteRevision: r.QuoteRevision, AttemptID: r.AttemptID, ReceiptID: uuid.New(), Reference: ob.Provider.Reference, ProviderOrder: pgtype.Text{String: ob.ProviderOrder, Valid: ob.ProviderOrder != ""}, Currency: job.Frozen.Quote.Currency, Amount: job.Frozen.Minor, Scale: int16(job.Frozen.Scale)}))
		if err != nil {
			return err
		}
		if job.Frozen.Quote.PaymentPart == "" {
			topic = "order.paid"
		}
	case ob.Native != nil:
		order = ob.Order
		if r.Funds == string(ledger.Captured) && ob.Version > r.OrderVersion.Int64 {
			reasons := []string{}
			for _, reason := range []struct {
				bit  ledger.Holds
				name string
			}{{ledger.Dispute, "dispute"}, {ledger.ManualReview, "manual_review"}, {ledger.StockShortfall, "stock_shortfall"}, {ledger.UnconfirmedTransfer, "unconfirmed_transfer"}} {
				if ob.Native.Holds&reason.bit != 0 {
					reasons = append(reasons, reason.name)
				}
			}
			if err := single(q.AdvanceCheckoutCaptureProjection(ctx, ledgerdb.AdvanceCheckoutCaptureProjectionParams{CheckoutID: r.CheckoutID, QuoteRevision: r.QuoteRevision, AttemptID: r.AttemptID, NewVersion: pgtype.Int8{Int64: ob.Version, Valid: true}, Reasons: reasons, WooOrderID: r.WooOrderID, PriorVersion: r.OrderVersion})); err != nil {
				return err
			}
		}
		switch {
		case job.Frozen.Quote.PaymentPart == "balance" && axes.Woo == ledger.Paid && r.Projection != string(ledger.Paid):
			topic = "order.paid"
		case !r.OrderVersion.Valid && axes.Woo == ledger.Pending && job.Frozen.Quote.PaymentPart == "":
			topic = "order.created"
		case axes.Woo == ledger.WooCancelled && r.Projection != string(ledger.WooCancelled) && job.Frozen.Quote.PaymentPart == "":
			topic = "order.cancelled"
		}
	}
	if topic == "" {
		return nil
	}
	event := uuid.NewSHA1(uuid.MustParse(job.Work.Command.ID), []byte(topic))
	_, err := q.PublishCheckoutOrderFact(ctx, ledgerdb.PublishCheckoutOrderFactParams{Topic: topic, EventID: event, BusinessKey: "checkout:" + job.Work.Command.ID, OrderID: strconv.FormatInt(order, 10)})
	return err
}

func CheckoutTime(ctx context.Context, db *pgxpool.Pool) (time.Time, error) {
	clock, err := ledgerdb.New(db).CheckoutClock(ctx)
	return clock.Time, err
}

func (d CheckoutDriver) AdmitCheckout(ctx context.Context, a CheckoutIntent) error {
	db := d.DB
	var f FrozenCheckout
	if !payableProvider(a.Provider) || json.Unmarshal(a.Quote, &f) != nil || !validFrozen(f, a.Provider) || a.Source == "" || a.Generation < 1 || a.Provider == "" || a.Consent != nil && a.Consent.Purpose != "checkout_marketing" && a.Consent.Purpose != "order_marketing" {
		return ErrCheckoutConflict
	}
	if err := d.checkPurchase(ctx, a, f); err != nil {
		return err
	}
	// BeginCheckout also handles an identical signed retry after a lost reply.
	// Step checks the original quote's PG deadline before any provider charge.
	now, err := CheckoutTime(ctx, db)
	if err != nil {
		return err
	}
	if now.Before(f.Issued) {
		return ErrCheckoutConflict
	}
	if now.Before(f.Expires) {
		if _, err := checkoutAllocationAmounts(f); err != nil {
			return err
		}
	}
	return d.keepAdmissionDenial(ctx, persistCheckout(ctx, db, a, now.Before(f.Expires), &d))
}

func ReadCheckoutResult(ctx context.Context, db *pgxpool.Pool, key CheckoutKey) (result ledger.CheckoutResult, err error) {
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		r, l, _, err := key.lock(ctx, ledgerdb.New(tx))
		if err != nil {
			return err
		}
		result = ledger.CheckoutResult{Axes: l.Axes(), Order: r.WooOrderID.Int64}
		return nil
	})
	return
}

func ResumeCheckout(ctx context.Context, db *pgxpool.Pool, a CheckoutIntent) error {
	return persistCheckout(ctx, db, a, false, nil)
}

func (d CheckoutDriver) BuyerStep(ctx context.Context, key CheckoutKey, resume bool) (ledger.Axes, *ledger.BuyerAction, error) {
	var action *ledger.BuyerAction
	d.buyerAction = &action
	d.resume = resume
	axes, err := d.Step(ctx, key)
	return axes, action, err
}
