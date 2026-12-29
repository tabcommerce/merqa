package orders

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math/big"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/pricing"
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
	Shipping         []LedgerRefundLine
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
	// TaxMinor is the share's tax per tax rate. Key zero preserves an
	// unattributed amount in the prepared request only. A provider receipt
	// must still agree on the exact rates before any money can move.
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
	rates  map[int64]*big.Rat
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
	return o.allocateAgainst(in, nil)
}

func (o *record) allocateAgainst(in RefundInput, capture refundCapture) (allocation, error) {
	return o.allocateRefund(in, capture, o.offline())
}

func (o *record) allocateRefund(in RefundInput, capture refundCapture, cash bool) (allocation, error) {
	out := allocation{amount: rat(in.Amount), tax: new(big.Rat)}
	if in.Restock && o.RestockPending != "" {
		return out, restockPending()
	}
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
	d := o.decimals()
	reserved := o.reservedReturns()
	quantities := make(map[int64]int64, len(in.Items))
	for _, item := range in.Items {
		if in.Restock && f.returned[item.ID] > 0 {
			return out, refuse(409, "return_already_received", "Stock was handled on receipt. Refund without restocking.")
		}
		line := o.line(item.ID)
		if line == nil || quantities[item.ID] != 0 {
			return out, ErrUnknownItem
		}
		if item.Quantity < 1 || item.Quantity > int(line.Quantity)-f.refunded[item.ID] {
			return out, ErrTooManyRefunds
		}
		if item.Quantity > int(line.Quantity)-f.refunded[item.ID]-reserved[item.ID] {
			return out, refuse(409, "return_unavailable", "These units are reserved by an open return.")
		}
		quantities[item.ID] = int64(item.Quantity)
	}
	// The payment boundary requires a fully itemized amount-only claim.
	// An offline goodwill adjustment may remain entirely on the header.
	all := !cash && len(in.Items) == 0 && !in.RefundShipping
	var selected []pricing.RefundBalance
	for _, l := range o.lines {
		qty := quantities[l.ID]
		if qty == 0 && !all {
			continue
		}
		balance, err := capture.remaining(l.ID, false, d,
			refundMoney{l.TotalNet, l.TotalTax, l.TaxesByRate}, refundMoney{l.RefundedNet, l.RefundedTax, l.RefundedTaxesByRate})
		if err != nil {
			return out, err
		}
		balance.Remaining, balance.Quantity = int64(l.Quantity)-int64(l.RefundedQty), qty
		selected = append(selected, balance)
	}
	if all || in.RefundShipping {
		for _, s := range o.shipping {
			balance, err := capture.remaining(s.ID, true, d,
				refundMoney{s.Amount, s.Tax, s.TaxesByRate}, refundMoney{s.RefundedTotal, s.RefundedTax, s.RefundedTaxesByRate})
			if err != nil {
				return out, err
			}
			selected = append(selected, balance)
		}
	}
	shares, excess, err := pricing.SplitRefund(roundMinor(out.amount, d), selected)
	if err != nil || (!cash && excess != 0) {
		return out, ErrRefundTooMuch
	}
	for _, sh := range shares {
		rates := map[int64]*big.Rat{}
		tax := new(big.Rat)
		for rate, n := range sh.Taxes {
			tax.Add(tax, scaled(n, d))
			if rate > 0 {
				rates[rate] = scaled(n, d)
			}
		}
		out.tax.Add(out.tax, tax)
		net := decimal(scaled(sh.Net, d))
		if sh.Shipping {
			out.shipping = append(out.shipping, refundedShipping{LineID: sh.ID, Net: net, Tax: decimal(tax), rates: rates})
		} else {
			out.lines = append(out.lines, refundedLine{LineID: sh.ID, Quantity: int(sh.Quantity), Net: net, Tax: decimal(tax), rates: rates})
		}
	}
	return out, nil
}

// A native capture records the exact amount collected for each rate.
// Rounding their sum instead can create or lose a cent on the same line.
type refundCapture map[string]struct {
	Net   int64           `json:"net"`
	Taxes map[int64]int64 `json:"taxes"`
}

type refundMoney struct {
	net, tax string
	rates    []byte
}

func (c refundCapture) remaining(id int64, shipping bool, d int, original, posted refundMoney) (pricing.RefundBalance, error) {
	b := pricing.RefundBalance{ID: id, Shipping: shipping}
	if c != nil {
		key := ref(id)
		if shipping {
			key = "shipping:" + key
		}
		line, ok := c[key]
		if !ok {
			return b, refundConflict()
		}
		b.Net, b.Taxes = line.Net, maps.Clone(line.Taxes)
	} else {
		b.Net = roundMinor(rat(original.net), d)
		rates, err := orderTaxShares(original.rates, roundMinor(rat(original.tax), d), shipping)
		if err != nil {
			return b, err
		}
		b.Taxes = rates
	}
	b.Net -= roundMinor(rat(posted.net), d)
	used := roundMinor(rat(posted.tax), d)
	if _, aggregate := b.Taxes[0]; aggregate && c == nil {
		b.Taxes[0] -= used
		return b, nil
	}
	var prior map[int64]json.Number
	if len(posted.rates) > 0 {
		if err := json.Unmarshal(posted.rates, &prior); err != nil {
			return b, err
		}
	}
	for rate, tax := range prior {
		n := roundMinor(rat(tax.String()), d)
		if n < 0 || n > b.Taxes[rate] || n > used {
			return b, ErrRefundTooMuch
		}
		if n > 0 {
			b.Taxes[rate] -= n
			used -= n
		}
	}
	if used != 0 {
		return b, ErrRefundTooMuch
	}
	return b, nil
}

// On an offline order, normalize the original high-precision breakdown once.
// Subsequent refunds consume the rates actually posted.
func orderTaxShares(original []byte, tax int64, shipping bool) (map[int64]int64, error) {
	base := map[int64]json.Number{}
	if shipping {
		if len(original) > 0 {
			if err := json.Unmarshal(original, &base); err != nil {
				return nil, err
			}
		}
	} else if len(original) > 0 {
		var rows []struct {
			ID    int64       `json:"rate_id"`
			Total json.Number `json:"total"`
		}
		if err := json.Unmarshal(original, &rows); err != nil {
			return nil, err
		}
		for _, row := range rows {
			base[row.ID] = row.Total
		}
	}
	if len(base) == 0 {
		// Keep aggregate-only historical tax unattributed.
		return map[int64]int64{0: tax}, nil
	}
	ids := slices.Sorted(maps.Keys(base))
	weights := make([]int64, len(ids))
	for i, id := range ids {
		weights[i] = roundMinor(rat(base[id].String()), 6)
	}
	originalCuts, err := pricing.ApportionMinor(tax, weights)
	if err != nil {
		return nil, err
	}
	rates := make(map[int64]int64, len(ids))
	for i, id := range ids {
		rates[id] = originalCuts[i]
	}
	return rates, nil
}

// roundMinor is r in the currency's minor units, half up.
func roundMinor(r *big.Rat, decimals int) int64 {
	scaled := new(big.Rat).Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)))
	scaled.Add(scaled, big.NewRat(1, 2))
	return new(big.Int).Div(scaled.Num(), scaled.Denom()).Int64()
}

// recordRefund writes a refund of money the store holds itself, behind the order's lock.
func (s *Service) recordRefund(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record, in RefundInput) error {
	a, err := o.allocateRefund(in, nil, true)
	if err != nil {
		return err
	}
	type allocationRow struct {
		LineID     int64            `json:"line_id,omitempty"`
		ShippingID int64            `json:"shipping_id,omitempty"`
		Quantity   int              `json:"quantity"`
		Net        string           `json:"net"`
		Tax        string           `json:"tax"`
		Rates      map[int64]string `json:"taxes_by_rate,omitempty"`
	}
	rows := make([]allocationRow, 0, len(a.lines)+len(a.shipping))
	for _, l := range a.lines {
		rates := make(map[int64]string, len(l.rates))
		for id, tax := range l.rates {
			rates[id] = decimal(tax)
		}
		rows = append(rows, allocationRow{LineID: l.LineID, Quantity: l.Quantity, Net: l.Net, Tax: l.Tax, Rates: rates})
	}
	for _, sh := range a.shipping {
		rates := make(map[int64]string, len(sh.rates))
		for id, tax := range sh.rates {
			rates[id] = decimal(tax)
		}
		rows = append(rows, allocationRow{ShippingID: sh.LineID, Net: sh.Net, Tax: sh.Tax, Rates: rates})
	}
	allocations, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	// Validate and lock stock before allocating a refund ID. Both adjustments
	// still commit together, and money-only refunds bypass inventory policy.
	restocked := false
	if in.Restock {
		restocked, err = s.restockRefund(ctx, tx, q, o, in)
		if err != nil {
			return err
		}
	}
	now := stamp(s.now())
	refundID, err := q.AdminInsertOrderRefund(ctx, sqlc.AdminInsertOrderRefundParams{OrderID: o.ID, Kind: "manual", Reason: in.Reason,
		Amount: decimal(a.amount), TaxAmount: decimal(a.tax), RefundShipping: in.RefundShipping, Allocations: allocations, Restocked: restocked, At: now})
	if err != nil {
		return err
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

func (s *Service) restockRefund(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record, in RefundInput) (bool, error) {
	if o.RestockPending != "" {
		return false, restockPending()
	}
	if err := lockInventoryForWrite(ctx, q); err != nil {
		return false, err
	}
	var requested []shippedItem
	for _, item := range in.Items {
		if o.line(item.ID).DeductedQty > 0 {
			requested = append(requested, shippedItem{LineID: item.ID, Quantity: item.Quantity})
		}
	}
	if len(requested) == 0 {
		return false, nil
	}
	raw, err := json.Marshal(requested)
	if err != nil {
		return false, err
	}
	rows, err := q.AdminReserveRefundStock(ctx, sqlc.AdminReserveRefundStockParams{OrderID: o.ID, Lines: raw})
	if err != nil {
		return false, err
	}
	given := map[int64]int{}
	var credits []units
	for _, r := range rows {
		given[r.LineID] += int(r.Units)
		credits = add(credits, r.OwnerID, r.LocationID, int64(r.Units))
	}
	// A cancellation may cover only backorders. Release exactly the
	// deductions reserved for this refund, never the full request quantity.
	if len(credits) == 0 {
		return false, nil
	}
	released := make([]shippedItem, 0, len(given))
	for _, item := range in.Items {
		if n := given[item.ID]; n > 0 {
			released = append(released, shippedItem{LineID: item.ID, Quantity: n})
		}
	}
	raw, err = json.Marshal(released)
	if err != nil {
		return false, err
	}
	if err := postRestock(ctx, tx, q, o, "order_refunded", credits); err != nil {
		return false, err
	}
	return true, q.AdminReleaseDeducted(ctx, sqlc.AdminReleaseDeductedParams{OrderID: o.ID, Lines: raw})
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
	if current.companyCard() && (in.RefundPayment || in.Restock || in.RefundShipping || len(in.Items) > 0) {
		return refundByReceipt()
	}
	if !current.offline() && !current.companyCard() {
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
		if o.companyCard() {
			ok, err := q.AdminCompanyCashReturn(ctx, o.ID)
			if err != nil {
				return err
			}
			if !ok || in.RefundPayment || in.Restock || in.RefundShipping || len(in.Items) > 0 {
				return refundByReceipt()
			}
		} else if !o.offline() {
			return refundConflict()
		}
		if err := s.recordRefund(ctx, tx, q, o, in); err != nil {
			return err
		}
		return receipt(ctx, q, actor.StoreID, id, key, "order.refund", want, "completed", map[string]any{"amount": in.Amount})
	})
}

func refundByReceipt() error {
	return refuse(409, "refund_by_receipt", "Refund each card payment from its original payment receipt. Record a cash deposit return only after the card balance has been refunded.")
}

func refundConflict() error {
	return refuse(409, "refund_conflict", "The payment ledger refused this refund. Reload the order and check its refunds before trying again.")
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
		rows, err := q.AdminOrderRefundCapture(ctx, held.ID)
		if err != nil {
			return err
		}
		var capture refundCapture
		if len(rows) > 1 || (len(rows) == 1 && json.Unmarshal(rows[0], &capture) != nil) {
			return refundConflict()
		}
		// Without a linked capture the ledger still decides availability.
		request, err = held.ledgerRequest(actor, in, capture)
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
			return refundConflict()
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
func (o *record) ledgerRequest(actor audit.Actor, in RefundInput, capture refundCapture) (LedgerRefund, error) {
	a, err := o.allocateAgainst(in, capture)
	if err != nil {
		return LedgerRefund{}, err
	}
	d := o.decimals()
	request := LedgerRefund{Store: actor.StoreID, Actor: actor.UserID, Command: commandKey("order.refund", o.ID, in.IdempotencyKey), OrderID: o.ID,
		OrderVersion: o.Version, CheckoutID: uuid.UUID(o.CheckoutID.Bytes), PaymentReference: o.ProviderReference, Currency: o.Currency,
		AmountMinor: roundMinor(a.amount, d), Reason: in.Reason, External: !in.RefundPayment, Restock: in.Restock, RefundShipping: in.RefundShipping}
	makeLine := func(id int64, qty int, net, tax string, rates map[int64]*big.Rat) LedgerRefundLine {
		line := LedgerRefundLine{LineID: id, Quantity: qty, NetMinor: roundMinor(rat(net), d), TaxMinor: map[int64]int64{}}
		for rate, share := range rates {
			line.TaxMinor[rate] = roundMinor(share, d)
		}
		if total := roundMinor(rat(tax), d); total > 0 && len(rates) == 0 {
			line.TaxMinor[0] = total
		}
		return line
	}
	for _, l := range a.lines {
		request.Lines = append(request.Lines, makeLine(l.LineID, l.Quantity, l.Net, l.Tax, l.rates))
	}
	for _, sh := range a.shipping {
		request.Shipping = append(request.Shipping, makeLine(sh.LineID, 0, sh.Net, sh.Tax, sh.rates))
	}
	return request, nil
}
