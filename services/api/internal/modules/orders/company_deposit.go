package orders

import (
	"context"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/business"
)

// A deposit is held against an unpaid order. It cannot be refunded as a
// settled payment or trigger order.paid until the balance is received.
type paymentActions struct {
	markPaid, receiveDeposit, returnDeposit, held bool
	deposit, balance                              string
}

func (o *record) companyCard() bool {
	p := business.Snapshot(o.BusinessPurchase)
	return o.PaymentMethod == "merqa_stripe" && p != nil && p.DepositAmount != ""
}

// Until a deposit is recorded, the selected payment may still be in flight.
// An existing deposit permits fulfilment under the original payment terms.
func (o *record) awaitingCardDeposit() bool {
	return o.companyCard() && o.FundsState == "unpaid" && !o.paymentActions().held
}

func (o *record) paymentActions() paymentActions {
	p := business.Snapshot(o.BusinessPurchase)
	if p == nil || (p.DepositPercent == 0 && p.DepositAmount == "" && p.BalanceAmount == "" && !p.DepositReceived) {
		return paymentActions{markPaid: o.payable()}
	}
	a := paymentActions{held: p.DepositReceived && o.FundsState == "unpaid"}
	if !o.payable() || o.draft() || !o.offline() || o.PaidAt.Valid || p.Terms <= 0 || p.DepositPercent <= 0 || p.DepositPercent >= 100 {
		return a
	}
	switch o.PaymentMethod {
	case "", "manual", "company_terms":
	default:
		return a
	}
	// The location may have changed since placement. Check the amounts
	// frozen on the order without repricing or rounding either half again.
	d, okD := minor(p.DepositAmount, o.decimals())
	b, okB := minor(p.BalanceAmount, o.decimals())
	total, okT := minor(o.TotalAmount, o.decimals())
	if !okD || !okB || !okT || d <= 0 || b <= 0 || total <= d || total-d != b {
		return a
	}
	a.deposit, a.balance = p.DepositAmount, p.BalanceAmount
	a.receiveDeposit = !p.DepositReceived
	a.returnDeposit = p.DepositReceived
	a.markPaid = p.DepositReceived
	return a
}

func (s *Service) recordDeposit(ctx context.Context, q *sqlc.Queries, o *record, receive bool, key string) error {
	actions := o.paymentActions()
	if receive && !actions.receiveDeposit || !receive && !actions.returnDeposit {
		return refuse(409, "not_payable", "This deposit cannot be recorded on the order now.")
	}
	n, err := q.AdminRecordCompanyDeposit(ctx, sqlc.AdminRecordCompanyDepositParams{Received: receive, At: stamp(s.now()), ID: o.ID})
	if err != nil {
		return err
	}
	if n != 1 {
		return errStale()
	}
	kind, body := "company_deposit_received", "Company deposit received"
	if !receive {
		kind, body = "company_deposit_returned", "Company deposit returned"
	}
	return companyPaymentNote(ctx, q, o, kind, body, actions.deposit, "deposit:"+key)
}

func companyPaymentNote(ctx context.Context, q *sqlc.Queries, o *record, kind, body, amount, event string) error {
	_, err := systemNote(ctx, q, o.ID, false, body+": "+amount+" "+o.Currency+".", event, kind, map[string]string{"amount": amount, "currency": o.Currency})
	return err
}
