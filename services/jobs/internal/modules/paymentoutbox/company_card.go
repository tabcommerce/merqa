package paymentoutbox

import (
	"context"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/domain/commerce/business"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

// The company order already owns its inventory. Neither collecting the
// balance nor retrying a card may reserve or deduct those units again.
func companyCardStep(ctx context.Context, q *sqlc.Queries, o sqlc.LockNativeCheckoutOrderRow, p checkoutwire.CheckoutProjection) (nativeStep, error) {
	var step nativeStep
	part := p.Quote.PaymentPart
	terms := business.Snapshot(o.BusinessPurchase)
	if terms == nil || terms.Review || (part != "deposit" && part != "balance") || terms.DepositReceived != (part == "balance") || o.FundsState != "unpaid" || p.Quote.PaymentMethod != "merqa_stripe" || o.Currency != p.Quote.Currency ||
		(part == "deposit" && p.Revision != 1) || (part == "balance" && p.Revision != 2) || (o.StockState != "reduced" && o.StockState != "none") {
		return step, errNativeCheckout
	}
	due := terms.DepositAmount
	if terms.DepositReceived {
		due = terms.BalanceAmount
	}
	if !equalDecimal(due, p.Quote.Totals["total"]) {
		return step, errNativeCheckout
	}
	switch p.Operation {
	case "prepare", "renew":
		if part != o.PaymentPart || !p.Expires.After(o.At.Time) {
			return step, errNativeCheckout
		}
		lines, err := q.NativeCheckoutLines(ctx, o.ID)
		if err != nil {
			return step, err
		}
		step.order = "pending"
		step.witness.Stock, step.witness.Projection, step.witness.Until = "reserved", "pending", p.Expires
		step.witness.Renewed = p.Operation == "renew"
		step.witness.OriginalLines = checkoutwire.CheckoutLineIDs{Items: lines.Items, Shipping: lines.Shipping}
		step.reservations = lines.Reservations
	case "settle_paid":
		if p.Reference == "" || p.Reference == o.ProviderReference {
			return step, errNativeCheckout
		}
		matched, err := q.CompanyCardCaptureMatches(ctx, sqlc.CompanyCardCaptureMatchesParams{Checkout: p.Checkout, Revision: p.Revision, Attempt: p.Attempt, NativeOrder: pgtype.Int8{Int64: o.ID, Valid: true}, Reference: p.Reference, PaymentPart: part})
		if err != nil {
			return step, err
		}
		if !matched {
			return step, errNativeCheckout
		}
		step.reference = p.Reference
		step.witness.Stock = "deducted"
		if part == "deposit" {
			step.order, step.witness.Projection = "pending", "deposit_received"
			step.noteKind, step.note = "company_deposit_received", "Company deposit received by card: "+due+" "+o.Currency
		} else {
			step.order, step.funds, step.paid = "processing", "paid", true
			step.witness.Projection, step.witness.Paid = "paid", true
			step.noteKind, step.note = "company_balance_received", "Company balance received by card: "+due+" "+o.Currency
		}
	case "settle_failed", "release":
		step.order, step.witness.Stock, step.witness.Projection = "failed", "released", "failed"
		if p.Operation == "release" {
			step.witness.Projection = "cancelled"
		}
		step.noteKind, step.note = "payment_failed", "Company card payment did not settle; inventory remains allocated"
	default:
		return step, errNativeCheckout
	}
	// Collection does not undo a shipment or complete an order twice.
	if part == "balance" && (o.OrderState == "completed" || o.OrderState == "processing") {
		step.order = o.OrderState
	}
	return step, nil
}
