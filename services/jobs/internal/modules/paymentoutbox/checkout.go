package paymentoutbox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

// errNativeCheckout means the command cannot be carried out against the order as
// it stands. Nothing was written and no receipt exists; payments reads it as unknown.
var errNativeCheckout = errors.New("native checkout command does not apply to the order")

// NativeCheckoutHandler carries out one checkout command against the store's own
// order and stock. A one-use permit from payments binds the request body to the
// live command lease. The order, its stock and the command's receipt change in
// one transaction, and the receipt is keyed by the command UUID: a command that
// already ran answers with its first witness and changes nothing.
func NativeCheckoutHandler(db *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		remote, err := netip.ParseAddrPort(r.RemoteAddr)
		nonce, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if err != nil || !remote.Addr().IsLoopback() || !ok || uuid.Validate(nonce) != nil || r.URL.RawQuery != "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 512<<10))
		var p checkoutwire.CheckoutProjection
		if err != nil || json.Unmarshal(body, &p) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		store, err := uuid.Parse(p.Store)
		command, cerr := uuid.Parse(p.Command)
		if err != nil || cerr != nil || store == uuid.Nil || command == uuid.Nil || uuid.Validate(p.Checkout) != nil || p.Revision < 1 || p.Attempt < 1 || p.Version < 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		permit := checkoutwire.CheckoutRelayDigest(nonce, body)
		_, err = sqlc.New(db).ClaimNativeCheckout(r.Context(), sqlc.ClaimNativeCheckoutParams{ExpectedIdentity: store, CommandID: command, Permit: permit[:], Operation: p.Operation, CheckoutID: p.Checkout, Revision: p.Revision, Attempt: p.Attempt})
		if errors.Is(err, pgx.ErrNoRows) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var proof checkoutwire.CheckoutWitness
		if err == nil {
			proof, err = executeNativeCheckout(r.Context(), db, store, command, p)
		}
		if err != nil || proof.Command != p.Command || proof.Order <= 0 || proof.Version <= 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(proof)
	}
}

func executeNativeCheckout(ctx context.Context, db *pgxpool.Pool, store, command uuid.UUID, p checkoutwire.CheckoutProjection) (checkoutwire.CheckoutWitness, error) {
	var proof checkoutwire.CheckoutWitness
	checkout, err := uuid.Parse(p.Checkout)
	if err != nil {
		return proof, errNativeCheckout
	}
	action := "checkout." + p.Operation
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		order, err := q.LockNativeCheckoutOrder(ctx, checkout)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNativeCheckout
		}
		if err != nil {
			return err
		}
		// Read under the order lock: two deliveries of one command are serialized
		// here, and the second finds the first one's receipt.
		raw, err := q.NativeCheckoutReceipt(ctx, sqlc.NativeCheckoutReceiptParams{CommandID: command, Action: action})
		if err == nil {
			return json.Unmarshal(raw, &proof)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if p.ReadOnly || p.Order != 0 && p.Order != order.ID || p.Version != 0 && p.Version != order.Version {
			return errNativeCheckout
		}
		var step nativeStep
		if order.HasDeposit || p.Quote.PaymentPart != "" {
			step, err = companyCardStep(ctx, q, order, p)
		} else {
			step, err = applyNativeCheckout(ctx, q, store, checkout, order, p)
		}
		if err != nil {
			return err
		}
		if err := sqlc.New(tx).PublishJobChanges(ctx, sqlc.PublishJobChangesParams{Topic: "inventory.changed", Ids: step.stockOwners}); err != nil {
			return err
		}
		next, err := q.AdvanceNativeCheckoutOrder(ctx, sqlc.AdvanceNativeCheckoutOrderParams{OrderID: order.ID, ExpectedVersion: order.Version,
			OrderState: step.order, FundsState: step.funds, StockState: step.stock, ProviderReference: step.reference, Shortfall: step.shortfall, Paid: step.paid, Deposit: step.witness.Projection == "deposit_received"})
		if err != nil {
			return err
		}
		if step.paid {
			if err := q.PublishSettledCheckout(ctx, order.ID); err != nil {
				return err
			}
		}
		proof = step.witness
		proof.Checkout, proof.Revision, proof.Attempt = p.Checkout, p.Revision, p.Attempt
		proof.Reservations = step.reservations
		proof.Command, proof.Order, proof.Version, proof.DisplayNumber = p.Command, order.ID, next.Version, order.Number
		proof.Holds = ledgerHolds(next.FulfillmentHolds)
		response, err := json.Marshal(proof)
		if err != nil {
			return err
		}
		if err := q.RecordNativeCheckoutReceipt(ctx, sqlc.RecordNativeCheckoutReceiptParams{OrderID: order.ID, CommandID: command, Action: action, Response: response, Kind: step.noteKind, Note: step.note}); err != nil {
			return err
		}
		return nil
	})
	return proof, err
}

type nativeStep struct {
	stockOwners                                    []int64
	reservations                                   json.RawMessage
	order, funds, stock, reference, note, noteKind string
	shortfall, paid                                bool
	witness                                        checkoutwire.CheckoutWitness
}

func applyNativeCheckout(ctx context.Context, q *sqlc.Queries, store, checkout uuid.UUID, o sqlc.LockNativeCheckoutOrderRow, p checkoutwire.CheckoutProjection) (nativeStep, error) {
	var s nativeStep
	until := p.Expires.UTC()
	payable := o.FundsState == "unpaid" && (o.OrderState == "pending" || o.OrderState == "failed")
	// Manual orders may already have deducted inventory during placement.
	// Keep that ownership through retries and never take it a second time.
	reduced := o.StockState == "reduced"
	hold := func() error {
		if reduced {
			s.order, s.stock = "pending", "reduced"
			s.witness.Stock, s.witness.Projection, s.witness.Until = "reserved", "pending", until
			return nil
		}
		if _, err := q.LockNativeCheckoutStock(ctx, o.ID); err != nil {
			return err
		}
		held, err := q.HoldNativeCheckoutStock(ctx, sqlc.HoldNativeCheckoutStockParams{OrderID: o.ID, CheckoutID: checkout, ExpiresAt: pgtype.Timestamptz{Time: until, Valid: true}})
		if err != nil {
			return err
		}
		s.order, s.stock = "pending", "reserved"
		s.witness.Stock, s.witness.Projection, s.witness.Until = "reserved", "pending", until
		if !held.Covered {
			s.stock, s.shortfall = "stock_shortfall", true
			s.witness.Stock, s.witness.Until = "stock_shortfall", time.Time{}
		}
		return nil
	}
	switch p.Operation {
	case "prepare":
		if !payable || !until.After(o.At.Time) || o.Currency != p.Quote.Currency || !equalDecimal(o.TotalAmount, p.Quote.Totals["total"]) {
			return s, errNativeCheckout
		}
		if err := hold(); err != nil {
			return s, err
		}

		s.note, s.noteKind = "Stock reserved for payment", "stock_reserved"
	case "renew":
		if !payable || o.OrderState != "pending" || !until.After(o.At.Time) {
			return s, errNativeCheckout
		}
		// A hold that ran out may have been taken by another checkout; it is
		// reserved again from what is left, never silently extended.
		if err := hold(); err != nil {
			return s, err
		}
		s.witness.Renewed = s.witness.Stock == "reserved"
	case "settle_paid", "settle_accepted":
		// A provider can confirm capture after the ledger has cancelled and
		// released this order. Preserve the capture for review without
		// reopening fulfillment or taking units from a later reservation.
		lateCapture := p.Operation == "settle_paid" && o.OrderState == "cancelled" && o.StockState == "released" && o.FundsState == "unpaid"
		if (!payable && !lateCapture) || p.Reference == "" || o.ProviderReference != "" && o.ProviderReference != p.Reference {
			return s, errNativeCheckout
		}
		var taken sqlc.DeductNativeCheckoutStockRow
		if reduced {
			taken.Deducted = true
		} else if !lateCapture {
			if _, err := q.LockNativeCheckoutStock(ctx, o.ID); err != nil {
				return s, err
			}
			var err error
			taken, err = q.DeductNativeCheckoutStock(ctx, o.ID)
			if err != nil {
				return s, err
			}
			s.stockOwners = taken.Owners
		}
		s.reference = p.Reference
		// The order keeps the Storefront's own word for units that left the
		// balances ("reduced"), which its cancellation gives back.
		switch {
		case !taken.Deducted:
			// The money exists and the units do not: the order waits for a person.
			s.order, s.stock, s.shortfall = "on-hold", "stock_shortfall", true
			s.witness.Stock, s.witness.Projection = "stock_shortfall", "on-hold"
			s.note, s.noteKind = "Payment received; stock is short", "payment_shortfall"
		case p.Operation == "settle_accepted":
			s.order, s.stock = "on-hold", "reduced"
			s.witness.Stock, s.witness.Projection = "deducted", "on-hold"
			s.note, s.noteKind = "Payment accepted by the provider; awaiting funds", "awaiting_funds"
		default:
			s.order, s.funds, s.stock, s.paid = "processing", "paid", "reduced", true
			s.witness.Stock, s.witness.Projection, s.witness.Paid = "deducted", "paid", true
			s.note, s.noteKind = "Payment received", "payment_received"
		}
	case "settle_failed", "release":
		if o.FundsState != "unpaid" {
			return s, errNativeCheckout
		}
		if _, err := q.ReleaseNativeCheckoutHolds(ctx, o.ID); err != nil {
			return s, err
		}
		s.stock, s.witness.Stock = "released", "released"
		if reduced {
			s.stock = "reduced"
			s.order, s.witness.Projection, s.note, s.noteKind = "failed", "failed", "Payment failed; inventory remains allocated", "payment_failed"
			if p.Operation == "release" {
				// The payment attempt expired. The merchant's placed order remains open.
				s.witness.Projection, s.note, s.noteKind = "cancelled", "Payment abandoned; inventory remains allocated", "payment_abandoned"
			}
		} else if p.Operation == "release" {
			s.order, s.witness.Projection, s.note = "cancelled", "cancelled", "Payment abandoned; stock released"
			s.noteKind = "payment_abandoned"
		} else {
			s.order, s.witness.Projection, s.note = "failed", "failed", "Payment failed; stock released"
			s.noteKind = "payment_failed"
		}
	default:
		return s, errNativeCheckout
	}
	if (p.Operation == "prepare" || p.Operation == "renew") && s.witness.Stock == "reserved" {
		lines, err := q.NativeCheckoutLines(ctx, o.ID)
		if err != nil {
			return s, err
		}
		s.reservations = lines.Reservations
		s.witness.OriginalLines = checkoutwire.CheckoutLineIDs{Items: lines.Items, Shipping: lines.Shipping}
	}
	return s, nil
}

// Only the reasons the payment ledger tracks are reported back to it.
func ledgerHolds(reasons []string) []string {
	out := []string{}
	for _, r := range reasons {
		switch r {
		case "stock_shortfall", "unconfirmed_transfer", "manual_review", "dispute":
			out = append(out, r)
		}
	}
	return out
}

func equalDecimal(a, b string) bool {
	norm := func(v string) (string, bool) {
		whole, frac, _ := strings.Cut(v, ".")
		frac = strings.TrimRight(frac, "0")
		whole = strings.TrimLeft(whole, "0")
		if strings.Trim(whole+frac, "0123456789") != "" || v == "" {
			return "", false
		}
		return whole + "." + frac, true
	}
	x, ok := norm(a)
	y, ok2 := norm(b)
	return ok && ok2 && x == y
}
