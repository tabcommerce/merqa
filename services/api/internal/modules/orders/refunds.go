package orders

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/platformevents"
)

// Refunds take one of two roads, by who holds the money.
//
// An order the store was paid for itself (cash, bank transfer, a payment the
// merchant recorded) is refunded here: the refund, the lines' refunded
// amounts, the order's refunded total and funds state, the optional restock
// and the receipt commit in one transaction behind the order's lock.
//
// An order a payment provider captured is refunded by the payment ledger:
// this module validates and allocates the refund, then hands it to
// PaymentLedger outside any transaction. The ledger moves the money (or
// records a refund the merchant made at the provider) and, once it is
// confirmed, the order's refunded total, refund record and note are projected
// from the ledger's confirmation — never written here, so the order and the
// ledger cannot disagree about what was refunded.

// PaymentLedger is the payment ledger as order refunds need it.
type PaymentLedger interface {
	// Refund refunds provider-captured funds once per Command; a repeat answers the first result.
	// It is called outside any database transaction.
	Refund(ctx context.Context, r LedgerRefund) (LedgerRefundResult, error)
}

// ErrLedgerConflict: the ledger refuses the refund as it stands (another refund is in flight, the
// balance no longer covers it, the command was first used for a different refund).
var ErrLedgerConflict = errors.New("the payment ledger refused this refund")

// LedgerRefund is one refund of an order's captured payment. Amounts are in the currency's minor units.
type LedgerRefund struct {
	Store, Actor uuid.UUID
	// Command names this refund attempt; it derives from the caller's idempotency key and the order.
	Command      uuid.UUID
	OrderID      int64
	OrderVersion int64 // the order's version this refund was decided on
	CheckoutID   uuid.UUID
	// PaymentReference is the provider's payment the order was captured under.
	PaymentReference string
	Currency         string
	AmountMinor      int64
	Lines            []LedgerRefundLine
	ShippingMinor    int64
	ShippingTaxMinor int64
	Reason           string
	// External records a refund the merchant already made at the provider instead of moving money.
	External       bool
	Restock        bool
	RefundShipping bool
}

// LedgerRefundLine is a refunded line's share of the amount.
type LedgerRefundLine struct {
	LineID   int64
	Quantity int
	NetMinor int64
	// TaxMinor is the share's tax per tax rate.
	TaxMinor map[int64]int64
}

// LedgerRefundResult is what the ledger did with the refund.
type LedgerRefundResult struct {
	// State is pending while the provider processes the refund and confirmed once the money moved.
	State       string
	AmountMinor int64
}

type RefundLine struct {
	ID       int64 `json:"id" doc:"Line item id"`
	Quantity int   `json:"quantity" minimum:"1"`
}

type RefundInput struct {
	Amount string       `json:"amount" pattern:"^\\d+(\\.\\d{1,4})?$" doc:"Total to refund, decimal"`
	Reason string       `json:"reason,omitempty" maxLength:"500"`
	Items  []RefundLine `json:"items,omitempty" maxItems:"200" doc:"Items being returned; their share of the amount is recorded on each line"`
	// Restock puts the refunded items back in stock.
	Restock bool `json:"restock"`
	// RefundPayment sends the money back through the payment provider;
	// false records a refund made outside the store (cash, bank transfer).
	RefundPayment  bool `json:"refund_payment"`
	RefundShipping bool `json:"refund_shipping,omitempty" doc:"Allocate remaining shipping and shipping tax to the refund"`
	// IdempotencyKey: one per refund attempt. A repeat with the same key
	// returns the first result instead of refunding twice.
	IdempotencyKey string `json:"idempotency_key" pattern:"^[A-Za-z0-9_-]{16,100}$"`
}

type refundedLine struct {
	LineID   int64  `json:"line_id"`
	Quantity int    `json:"quantity"`
	Net      string `json:"net"`
	Tax      string `json:"tax"`
	rates    map[int64]*big.Rat
}

type refundedShipping struct {
	LineID int64  `json:"line_id"`
	Net    string `json:"net"`
	Tax    string `json:"tax"`
}

// allocation is a refund's amount spread over what it gives back.
type allocation struct {
	amount   *big.Rat
	tax      *big.Rat
	lines    []refundedLine
	shipping []refundedShipping
}

// allocate checks a refund against the order and splits it: each returned line's net and tax by
// quantity, the shipping still unrefunded when asked, all scaled down together when they add up to
// more than the amount (the merchant may refund less than the items' full price).
func (o *record) allocate(in RefundInput) (allocation, error) {
	out := allocation{amount: rat(in.Amount), tax: new(big.Rat)}
	if out.amount.Sign() <= 0 {
		return out, ErrNothingRefund
	}
	if !o.holdsFunds() {
		return out, refuse(409, "not_refundable", "This order holds no payment to refund.")
	}
	if left := new(big.Rat).Sub(rat(o.TotalAmount), rat(o.RefundedTotal)); out.amount.Cmp(left) > 0 {
		return out, ErrRefundTooMuch
	}
	if _, whole := minor(in.Amount, o.decimals()); !whole {
		return out, refuse(422, "refund_amount_invalid", "The refund has more decimals than "+o.Currency+" has.")
	}
	f := o.facts()
	type share struct {
		net, tax *big.Rat
		rates    map[int64]*big.Rat
	}
	shares := make([]share, 0, len(in.Items))
	sum := new(big.Rat)
	seen := map[int64]bool{}
	for _, item := range in.Items {
		if in.Restock && f.returned[item.ID] > 0 {
			return out, refuse(409, "return_already_received", "Stock was handled on receipt. Refund without restocking.")
		}
		line := o.line(item.ID)
		if line == nil || seen[item.ID] {
			return out, ErrUnknownItem
		}
		seen[item.ID] = true
		if item.Quantity < 1 || item.Quantity > int(line.Quantity)-f.refunded[item.ID] {
			return out, ErrTooManyRefunds
		}
		// Subtract what this line actually returned from the cumulative share for
		// its units. The last unit can then take the remaining net and tax.
		part := big.NewRat(int64(line.RefundedQty)+int64(item.Quantity), int64(line.Quantity))
		unrefundedShare := func(total, refunded string) *big.Rat {
			remaining := new(big.Rat).Mul(rat(total), part)
			remaining.Sub(remaining, rat(refunded))
			if remaining.Sign() < 0 {
				remaining.SetInt64(0)
			}
			return remaining
		}
		sh := share{net: unrefundedShare(line.TotalNet, line.RefundedNet), tax: unrefundedShare(line.TotalTax, line.RefundedTax), rates: map[int64]*big.Rat{}}
		taxPart := new(big.Rat)
		if total := rat(line.TotalTax); total.Sign() > 0 {
			taxPart.Quo(sh.tax, total)
		}
		var rates []struct {
			RateID int64  `json:"rate_id"`
			Total  string `json:"total"`
		}
		_ = json.Unmarshal(line.TaxesByRate, &rates)
		for _, r := range rates {
			sh.rates[r.RateID] = new(big.Rat).Mul(rat(r.Total), taxPart)
		}
		sum.Add(sum, sh.net).Add(sum, sh.tax)
		shares = append(shares, sh)
	}
	type delivery struct {
		id       int64
		net, tax *big.Rat
	}
	var deliveries []delivery
	if in.RefundShipping {
		for _, s := range o.shipping {
			d := delivery{id: s.ID, net: new(big.Rat).Sub(rat(s.Amount), rat(s.RefundedTotal)), tax: new(big.Rat).Sub(rat(s.Tax), rat(s.RefundedTax))}
			if d.net.Sign() > 0 || d.tax.Sign() > 0 {
				sum.Add(sum, d.net).Add(sum, d.tax)
				deliveries = append(deliveries, d)
			}
		}
	}
	factor := big.NewRat(1, 1)
	if sum.Sign() > 0 && sum.Cmp(out.amount) > 0 {
		factor.Quo(out.amount, sum)
	}
	for i, sh := range shares {
		net, tax := sh.net.Mul(sh.net, factor), sh.tax.Mul(sh.tax, factor)
		for id := range sh.rates {
			sh.rates[id].Mul(sh.rates[id], factor)
		}
		out.tax.Add(out.tax, tax)
		out.lines = append(out.lines, refundedLine{LineID: in.Items[i].ID, Quantity: in.Items[i].Quantity, Net: decimal(net), Tax: decimal(tax), rates: sh.rates})
	}
	for _, d := range deliveries {
		net, tax := d.net.Mul(d.net, factor), d.tax.Mul(d.tax, factor)
		out.tax.Add(out.tax, tax)
		out.shipping = append(out.shipping, refundedShipping{LineID: d.id, Net: decimal(net), Tax: decimal(tax)})
	}
	return out, nil
}

// roundMinor is r in the currency's minor units, half up.
func roundMinor(r *big.Rat, decimals int) int64 {
	scaled := new(big.Rat).Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)))
	scaled.Add(scaled, big.NewRat(1, 2))
	return new(big.Int).Div(scaled.Num(), scaled.Denom()).Int64()
}

// recordRefund writes a refund of money the store holds itself, behind the order's lock.
func (s *Service) recordRefund(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record, in RefundInput) error {
	a, err := o.allocate(in)
	if err != nil {
		return err
	}
	lines, err := json.Marshal(append([]refundedLine{}, a.lines...))
	if err != nil {
		return err
	}
	shipping, err := json.Marshal(append([]refundedShipping{}, a.shipping...))
	if err != nil {
		return err
	}
	now := stamp(s.now())
	refundID, err := q.AdminInsertOrderRefund(ctx, sqlc.AdminInsertOrderRefundParams{OrderID: o.ID, Kind: "manual", Reason: in.Reason,
		Amount: decimal(a.amount), TaxAmount: decimal(a.tax), RefundShipping: in.RefundShipping, Lines: lines, ShippingLines: shipping, Restocked: in.Restock, At: now})
	if err != nil {
		return err
	}
	if len(a.lines) > 0 {
		if err := q.AdminRefundOrderLines(ctx, sqlc.AdminRefundOrderLinesParams{OrderID: o.ID, Lines: lines}); err != nil {
			return err
		}
	}
	if len(a.shipping) > 0 {
		if err := q.AdminRefundShippingLines(ctx, sqlc.AdminRefundShippingLinesParams{OrderID: o.ID, Lines: shipping}); err != nil {
			return err
		}
	}
	refunded := new(big.Rat).Add(rat(o.RefundedTotal), a.amount)
	funds := "partially_refunded"
	if refunded.Cmp(rat(o.TotalAmount)) >= 0 {
		funds = "refunded"
	}
	if err := recordDiscountRefund(ctx, q, o, funds == "refunded"); err != nil {
		return err
	}
	if _, err := q.AdminSetOrderRefunded(ctx, sqlc.AdminSetOrderRefundedParams{RefundedTotal: decimal(refunded), FundsState: funds, At: now, ID: o.ID}); err != nil {
		return err
	}
	if in.Restock {
		if err := s.restockRefund(ctx, tx, q, o, in); err != nil {
			return err
		}
	}
	if err := platformevents.PublishRefund(ctx, tx, o.ID, refundID); err != nil {
		return err
	}
	body := "Refund of " + amount(decimal(a.amount), o.decimals()) + " " + o.Currency + " recorded."
	if in.Reason != "" {
		body += " Reason: " + in.Reason
	}
	_, err = systemNote(ctx, q, o.ID, false, body, "", "refund_recorded", map[string]string{"amount": amount(decimal(a.amount), o.decimals()), "currency": o.Currency, "reason": in.Reason})
	return err
}

func (s *Service) restockRefund(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record, in RefundInput) error {
	wanted := map[int64]int{}
	for _, item := range in.Items {
		wanted[item.ID] += item.Quantity
	}
	return s.restock(ctx, tx, q, o, wanted, "order_refunded")
}

// Refund refunds an order. It is never retried automatically: a repeat with the same idempotency
// key answers the first result.
func (s *Service) Refund(ctx context.Context, actor audit.Actor, id int64, in RefundInput) (Order, error) {
	err := s.refund(ctx, actor, id, in)
	s.audit(ctx, actor, audit.Write{Action: "order.refund", ResourceType: "order", ResourceID: ref(id), Request: in}, err)
	if err != nil {
		return Order{}, err
	}
	return s.readAfterWrite(ctx, actor.StoreID, id)
}

func (s *Service) refund(ctx context.Context, actor audit.Actor, id int64, in RefundInput) error {
	if rat(in.Amount).Sign() <= 0 {
		return ErrNothingRefund
	}
	current, err := load(ctx, sqlc.New(s.deps.DB), actor.StoreID, id)
	if err != nil {
		return err
	}
	if !current.offline() {
		return s.ledgerRefund(ctx, actor, current, in)
	}
	if in.RefundPayment {
		return refuse(422, "gateway_refund_unavailable", "This order was not paid through a payment provider. Record the refund instead.")
	}
	key, want := commandKey("order.refund", id, in.IdempotencyKey), digest(in)
	return s.lockedTx(ctx, actor.StoreID, id, func(tx pgx.Tx, q *sqlc.Queries, o *record) error {
		if _, found, err := replayed(ctx, q, actor.StoreID, key, "order.refund", want); err != nil || found {
			return err
		}
		if err := s.recordRefund(ctx, tx, q, o, in); err != nil {
			return err
		}
		return receipt(ctx, q, actor.StoreID, id, key, "order.refund", want, "completed", map[string]any{"amount": in.Amount})
	})
}

// ledgerRefund hands a refund of provider-captured funds to the payment ledger. No transaction and no
// row lock is held across the call: the ledger owns the money and its own idempotency.
func (s *Service) ledgerRefund(ctx context.Context, actor audit.Actor, o *record, in RefundInput) error {
	if s.deps.Ledger == nil {
		return refuse(503, "payment_ledger_unavailable", "Refunds of provider payments are not available right now. Try again later.")
	}
	const action = "order.refund.request"
	key, want := commandKey(action, o.ID, in.IdempotencyKey), digest(in)
	var request LedgerRefund
	err := s.locked(ctx, actor.StoreID, o.ID, func(q *sqlc.Queries, held *record) error {
		row, found, err := replayed(ctx, q, actor.StoreID, key, action, want)
		if err != nil {
			return err
		}
		if found {
			return json.Unmarshal(row.Response, &request)
		}
		request, err = held.ledgerRequest(actor, in)
		if err != nil {
			return err
		}
		return receipt(ctx, q, actor.StoreID, o.ID, key, action, want, "prepared", request)
	})
	if err != nil {
		return err
	}
	if _, err := s.deps.Ledger.Refund(ctx, request); err != nil {
		var refusal *Refusal
		switch {
		case errors.As(err, &refusal):
			return err
		case errors.Is(err, ErrLedgerConflict):
			return refuse(409, "refund_conflict", "The payment ledger refused this refund. Reload the order and check its refunds before trying again.")
		}
		return refuse(503, "refund_unconfirmed", "The payment ledger did not confirm this refund. Retry with the same request; it will not refund twice.")
	}
	// The ledger has the refund. What follows changes neither money nor the order's version, which the
	// ledger's confirmation is projected against.
	return s.locked(ctx, actor.StoreID, o.ID, func(q *sqlc.Queries, held *record) error {
		event := "refund-request:" + request.Command.String()
		body := "Refund of " + amount(in.Amount, o.decimals()) + " " + o.Currency + " sent to the payment provider."
		if request.External {
			body = "Refund of " + amount(in.Amount, o.decimals()) + " " + o.Currency + " made at the payment provider recorded."
		}
		kind := "refund_requested"
		if request.External {
			kind = "external_refund"
		}
		_, err := systemNote(ctx, q, o.ID, false, body, event, kind, map[string]string{"amount": amount(in.Amount, o.decimals()), "currency": o.Currency})
		return err
	})
}

// ledgerRequest freezes the monetary allocation and order version before the external call.
func (o *record) ledgerRequest(actor audit.Actor, in RefundInput) (LedgerRefund, error) {
	a, err := o.allocate(in)
	if err != nil {
		return LedgerRefund{}, err
	}
	d := o.decimals()
	request := LedgerRefund{Store: actor.StoreID, Actor: actor.UserID, Command: commandKey("order.refund", o.ID, in.IdempotencyKey), OrderID: o.ID,
		OrderVersion: o.Version, CheckoutID: uuid.UUID(o.CheckoutID.Bytes), PaymentReference: o.ProviderReference, Currency: o.Currency,
		AmountMinor: roundMinor(a.amount, d), Reason: in.Reason, External: !in.RefundPayment, Restock: in.Restock, RefundShipping: in.RefundShipping}
	for _, l := range a.lines {
		line := LedgerRefundLine{LineID: l.LineID, Quantity: l.Quantity, NetMinor: roundMinor(rat(l.Net), d), TaxMinor: map[int64]int64{}}
		for rate, tax := range l.rates {
			line.TaxMinor[rate] = roundMinor(tax, d)
		}
		request.Lines = append(request.Lines, line)
	}
	for _, sh := range a.shipping {
		request.ShippingMinor += roundMinor(rat(sh.Net), d)
		request.ShippingTaxMinor += roundMinor(rat(sh.Tax), d)
	}
	return request, nil
}
