package orders

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/platform/eventbus"
)

var ErrOperationInvalid = errors.New("reload the order and provide a valid operation, version and explicit item quantities")
var operationVersion = regexp.MustCompile(`^[a-f0-9]{64}$`)

type OperationLine struct {
	ShipmentID  int64 `json:"shipment_id,omitempty" minimum:"1"`
	ID          int64 `json:"id" minimum:"0"`
	ProductID   int64 `json:"product_id" minimum:"0"`
	VariationID int64 `json:"variation_id" minimum:"0"`
	Quantity    int   `json:"quantity" minimum:"0" maximum:"10000"`
	Restock     *bool `json:"restock,omitempty"`
}
type CancelOptions struct {
	RefundAmount   string
	Restock        bool
	NotifyCustomer bool
}

type OperationInput struct {
	Cancel          *CancelOptions  `json:"-"`
	Key             string          `json:"key" format:"uuid"`
	ExpectedVersion string          `json:"expected_version,omitempty" pattern:"^[a-f0-9]{64}$"`
	Reason          string          `json:"reason,omitempty" maxLength:"1000"`
	Note            string          `json:"note,omitempty" maxLength:"1000"`
	State           string          `json:"state,omitempty" enum:"closed,cancelled"`
	Lines           []OperationLine `json:"lines,omitempty" maxItems:"100"`
	// Send invoice only (order-operations.md "Collecting payment"): the recipient of this send, Bcc
	// from the store sender and the acting staff member, and an optional plain-text message.
	To            string   `json:"to,omitempty" maxLength:"254"`
	Bcc           []string `json:"bcc,omitempty" maxItems:"5"`
	CustomMessage string   `json:"custom_message,omitempty" maxLength:"5000"`
}
type OperationOutcome struct {
	ID            int64  `json:"id"`
	Key           string `json:"key"`
	Status        string `json:"status" enum:"saved,failed,unknown,reviewed"`
	Message       string `json:"message"`
	ReturnID      string `json:"return_id,omitempty"`
	ReplacementID int64  `json:"replacement_id,omitempty"`
}
type OperationOrderLine struct {
	Returnable       int    `json:"returnable,omitempty" minimum:"0"`
	ID               int64  `json:"id"`
	ProductID        int64  `json:"product_id"`
	VariationID      int64  `json:"variation_id"`
	Name             string `json:"name"`
	Quantity         int    `json:"quantity"`
	Total            string `json:"total"`
	RefundedQuantity int    `json:"refunded_quantity"`
	// Units a restock can put back into stock: what the line still holds out of it (0 when stock isn't tracked or was never taken).
	Restockable int `json:"restockable" minimum:"0"`
}
type ReturnLine struct {
	ID        int64 `json:"id"`
	Quantity  int   `json:"quantity"`
	Received  int   `json:"received"`
	Restocked int   `json:"restocked"`
}

// ReturnDisposition records the actual result of a single receipt line.
// Restock on the request expresses intent only.
type ReturnDisposition struct {
	ID         int64 `json:"id"`
	ShipmentID int64 `json:"shipment_id,omitempty"`
	LocationID int64 `json:"location_id,omitempty"`
	Received   int   `json:"received"`
	Restocked  int   `json:"restocked"`
	Damaged    int   `json:"damaged"`
	Other      int   `json:"other"`
}
type ReturnReceipt struct {
	Dispositions []ReturnDisposition `json:"dispositions,omitempty"`

	Key   string          `json:"key"`
	At    string          `json:"at"`
	Lines []OperationLine `json:"lines"`
}
type ItemReturn struct {
	ID            string          `json:"id"`
	Status        string          `json:"status" enum:"authorized,partial,received,closed,cancelled"`
	Reason        string          `json:"reason"`
	CreatedAt     string          `json:"created_at"`
	Lines         []ReturnLine    `json:"lines"`
	Receipts      []ReturnReceipt `json:"receipts"`
	ReplacementID int64           `json:"replacement_id"`
}
type PendingOperation struct {
	Lines  []PendingRestockLine `json:"lines,omitempty"`
	Key    string               `json:"key"`
	Action string               `json:"action"`
	Status string               `json:"status"`
}

// ExchangeSource points to the received return that created this replacement.
type ExchangeSource struct {
	OrderID     int64                `json:"order_id"`
	OrderNumber string               `json:"order_number"`
	ReturnID    string               `json:"return_id" format:"uuid"`
	Lines       []ExchangeSourceLine `json:"lines"`
}

type ExchangeSourceLine struct {
	Name     string `json:"name"`
	Quantity int    `json:"quantity" minimum:"1"`
}

// Operations is the order state the Admin acts on; CanMarkPaid and CanSendInvoice say what the store accepts now.
type Operations struct {
	InvoiceNeedsCustomerRead bool            `json:"-"`
	ExchangeSource           *ExchangeSource `json:"exchange_source,omitempty"`
	AllowedStatuses          []string        `json:"allowed_statuses,omitempty"`
	CanCancel                bool            `json:"can_cancel,omitempty"`
	CanRefund                bool            `json:"can_refund,omitempty"`

	ID                     int64                `json:"id"`
	Version                string               `json:"version"`
	Editable               bool                 `json:"editable"`
	EditReason             string               `json:"edit_reason"`
	Currency               string               `json:"currency"`
	Total                  string               `json:"total"`
	PaymentURL             string               `json:"payment_url"`
	CanReceiveDeposit      bool                 `json:"can_receive_deposit,omitempty"`
	CanReturnDeposit       bool                 `json:"can_return_deposit,omitempty"`
	CanMarkPaid            bool                 `json:"can_mark_paid"`
	GatewayRefundAvailable bool                 `json:"gateway_refund_available,omitempty" doc:"The order was paid through a payment provider that accepts refunds. An absent flag means record only."`
	CanSendInvoice         bool                 `json:"can_send_invoice"`
	InvoiceEmail           string               `json:"invoice_email"`
	Lines                  []OperationOrderLine `json:"lines"`
	Returns                []ItemReturn         `json:"returns"`
	PendingOperation       *PendingOperation    `json:"pending_operation"`
}

// payable: the merchant may record a payment the store received outside a payment provider.
func (o *record) payable() bool {
	return o.FundsState == "unpaid" && (o.draft() || o.OrderState == "pending" || o.OrderState == "on-hold" || o.OrderState == "processing" || o.OrderState == "completed")
}

func (s *Service) Operations(ctx context.Context, store uuid.UUID, id int64) (Operations, error) {
	q := sqlc.New(s.deps.DB)
	o, err := load(ctx, q, store, id)
	if err != nil {
		return Operations{}, err
	}
	f := o.facts()
	payments := o.paymentActions()
	out := Operations{ID: o.ID, Version: o.token(), EditReason: "Changing the items of a placed order is not available.", Currency: o.Currency,
		Total: amount(o.TotalAmount, o.decimals()), CanMarkPaid: payments.markPaid, GatewayRefundAvailable: !o.offline() && o.holdsFunds() && s.deps.Ledger != nil,
		InvoiceEmail: address(o.BillingAddress).Email, Lines: []OperationOrderLine{}, Returns: []ItemReturn{}}
	out.InvoiceNeedsCustomerRead = o.draft() && o.CustomerID != 0
	out.PaymentURL, out.CanSendInvoice, err = o.invoiceCheckout(ctx, q, false)
	if err != nil {
		return Operations{}, err
	}
	if o.RestockPending != "" {
		lines, err := pendingRestockLines(ctx, q, o.ID, uuid.MustParse(o.RestockPending))
		if err != nil {
			return Operations{}, err
		}
		if len(lines) > 0 {
			out.PendingOperation = &PendingOperation{Key: o.RestockPending, Action: "refund.restock", Status: "review", Lines: lines}
		}
	}
	out.CanRefund = o.holdsFunds() && rat(o.TotalAmount).Cmp(rat(o.RefundedTotal)) > 0
	if o.companyCard() {
		out.GatewayRefundAvailable = false
		if out.CanRefund {
			out.CanRefund, err = q.AdminCompanyCashReturn(ctx, id)
			if err != nil {
				return Operations{}, err
			}
		}
	}
	out.CanReceiveDeposit = payments.receiveDeposit
	out.CanReturnDeposit = payments.returnDeposit
	out.CanCancel = (!o.awaitingCardDeposit() || o.OrderState == "failed") && !payments.held && allowed(o.OrderState, "cancelled") && len(o.fulfillments) == 0 && (!o.holdsFunds() || o.offline())
	for _, state := range transitions[o.OrderState] {
		if !o.awaitingCardDeposit() && state != "cancelled" && !(state == "completed" && len(o.FulfillmentHolds) > 0) {
			out.AllowedStatuses = append(out.AllowedStatuses, state)
		}
	}
	available := o.returnable(f)
	for _, l := range o.lines {
		out.Lines = append(out.Lines, OperationOrderLine{Returnable: available[l.ID], ID: l.ID, ProductID: l.ProductID, VariationID: l.VariantID, Name: lineName(l), Quantity: int(l.Quantity),
			Total: amount(l.TotalNet, o.decimals()), RefundedQuantity: f.refunded[l.ID], Restockable: int(l.DeductedQty)})
	}
	for _, r := range o.returns {
		i := len(out.Returns) - 1
		if i < 0 || out.Returns[i].ID != r.ID.String() {
			out.Returns = append(out.Returns, ItemReturn{ID: r.ID.String(), Status: r.Status, Reason: r.Reason, CreatedAt: gmt(r.CreatedAt), Lines: []ReturnLine{},
				Receipts: []ReturnReceipt{}, ReplacementID: r.ReplacementOrderID})
			i++
		}
		if r.LineID > 0 {
			out.Returns[i].Lines = append(out.Returns[i].Lines, ReturnLine{ID: r.LineID, Quantity: int(r.AuthorizedQty), Received: int(r.ReceivedQty), Restocked: int(r.RestockedQty)})
		}
	}
	source, err := q.AdminExchangeSource(ctx, o.ID)
	if err != nil {
		return Operations{}, err
	}
	if len(source) > 0 {
		first := source[0]
		out.ExchangeSource = &ExchangeSource{OrderID: first.OrderID, OrderNumber: first.OrderNumber, ReturnID: first.ReturnID.String()}
		for _, r := range source {
			out.ExchangeSource.Lines = append(out.ExchangeSource.Lines, ExchangeSourceLine{Name: orderLineTitle(r.Title, r.VariantTitle), Quantity: int(r.Quantity)})
		}
	}
	if len(out.Returns) > 0 {
		rows, err := q.AdminReturnReceipts(ctx, o.ID)
		if err != nil {
			return Operations{}, err
		}
		byID := make(map[string]*ItemReturn, len(out.Returns))
		for i := range out.Returns {
			byID[out.Returns[i].ID] = &out.Returns[i]
		}
		for _, row := range rows {
			if target := byID[row.ReturnID]; target != nil {
				var received ReturnReceipt
				if err := json.Unmarshal(row.Receipt, &received); err != nil {
					return Operations{}, err
				}
				target.Receipts = append(target.Receipts, received)
			}
		}
	}
	return out, nil
}

// operation is the receipt action of every keyed order operation: one key is one operation on one order,
// so a recheck finds it by key alone.
const operation = "order.operation"

type operationRequest struct {
	ReturnID string         `json:"return_id,omitempty"`
	Action   string         `json:"action"`
	Input    OperationInput `json:"input"`
	Cancel   *CancelOptions `json:"cancel,omitempty"`
}

// Operate runs one keyed operation on an order at the version the merchant saw. The operation and its
// receipt commit together, so its outcome is never unknown: a recheck of a key without a receipt says
// the operation was not applied.
func (s *Service) Operate(ctx context.Context, actor audit.Actor, id int64, action, returnID string, in OperationInput) (OperationOutcome, error) {
	if _, err := uuid.Parse(in.Key); err != nil || id < 1 {
		return OperationOutcome{}, ErrOperationInvalid
	}
	if action != "recheck" && !operationVersion.MatchString(in.ExpectedVersion) {
		return OperationOutcome{}, ErrOperationInvalid
	}
	if strings.HasPrefix(action, "return-") && action != "return-authorize" {
		if _, err := uuid.Parse(returnID); err != nil {
			return OperationOutcome{}, ErrOperationInvalid
		}
	}
	switch action {
	case "cancel":
		if in.Cancel == nil || utf8.RuneCountInString(in.Reason) > 1000 {
			return OperationOutcome{}, ErrOperationInvalid
		}
		if a := in.Cancel.RefundAmount; a != "" && (!manualMoney.MatchString(a) || rat(a).Sign() <= 0) {
			return OperationOutcome{}, ErrOperationInvalid
		}
	case "review":
		if strings.TrimSpace(in.Note) == "" || utf8.RuneCountInString(in.Note) > 1000 {
			return OperationOutcome{}, ErrOperationInvalid
		}
	case "deposit-receive", "deposit-return", "mark-paid", "recheck", "return-authorize", "return-receive", "return-exchange", "return-close":
	case "edit":
		// Changing a placed order's items has no native operation yet.
		err := refuse(422, "order_operation_unsupported", "This operation is not available for this store yet.")
		s.audit(ctx, actor, audit.Write{Action: audit.OperationAction("order", action), ResourceType: "order", ResourceID: ref(id), Request: map[string]any{"operation_key": in.Key, "items": len(in.Lines)}}, err)
		return OperationOutcome{}, err
	default:
		return OperationOutcome{}, ErrOperationInvalid
	}
	out := OperationOutcome{ID: id, Key: in.Key, Status: "saved"}
	key := commandKey(operation, id, in.Key)
	want := digest(operationRequest{ReturnID: returnID, Action: action, Input: in, Cancel: in.Cancel})
	err := s.lockedTx(ctx, actor.StoreID, id, func(tx pgx.Tx, q *sqlc.Queries, o *record) error {
		row, err := q.AdminOrderReceipt(ctx, key)
		found := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var first struct {
			Action  string           `json:"action"`
			Outcome OperationOutcome `json:"outcome"`
		}
		if found {
			_ = json.Unmarshal(row.Response, &first)
		}
		var received ReturnReceipt
		answer := func(o OperationOutcome) error {
			payload := map[string]any{"action": action, "outcome": o}
			if action == "return-receive" {
				received.Key, received.At, received.Lines = in.Key, s.now().UTC().Format(time.RFC3339), in.Lines
				payload["receipt"] = received
			}
			return receipt(ctx, q, actor.StoreID, id, key, operation, want, o.Status, payload)
		}
		switch action {
		case "recheck":
			if !found {
				out.Status, out.Message = "failed", "This operation was not applied. It is safe to run it again."
				return nil
			}
			out = first.Outcome
			out.ID, out.Key, out.Status = id, in.Key, row.Status
			return nil
		case "review":
			out.Status = "reviewed"
			if found {
				if _, err := q.AdminReviewOrderReceipt(ctx, sqlc.AdminReviewOrderReceiptParams{ReviewNote: in.Note, OrderID: id, IntentKey: key}); err != nil {
					return err
				}
			} else if err := answer(out); err != nil {
				return err
			}
			_, err := note(ctx, q, actor.StoreID, id, "staff", "", false, "Operation reviewed: "+in.Note, "review:"+in.Key)
			return err
		}
		if found {
			if first.Action != action || string(row.IntentDigest) != string(want) {
				return errKeyReused()
			}
			out = first.Outcome
			return nil
		}
		if o.token() != in.ExpectedVersion {
			return errStale()
		}
		switch action {
		case "deposit-receive", "deposit-return":
			err = s.recordDeposit(ctx, q, o, action == "deposit-receive", in.Key)
		case "mark-paid":
			err = s.markPaid(ctx, tx, q, o)
		case "cancel":
			err = s.cancelOperation(ctx, tx, q, o, in)
		default:
			err = s.changeReturn(ctx, tx, q, o, action, returnID, in, &out, &received)
		}
		if err != nil {
			return err
		}
		return answer(out)
	})
	var refusal *Refusal
	if errors.As(err, &refusal) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrNothingRefund) || errors.Is(err, ErrRefundTooMuch) {
		s.audit(ctx, actor, audit.Write{Action: audit.OperationAction("order", action), ResourceType: "order", ResourceID: ref(id), Request: map[string]any{"operation_key": in.Key}}, err)
		return OperationOutcome{}, err
	}
	if err != nil {
		// Nothing committed: the transaction is the operation.
		out = OperationOutcome{ID: id, Key: in.Key, Status: "unknown", Message: "The store did not confirm this operation. Recheck it before trying again."}
	}
	if action != "recheck" {
		s.audit(ctx, actor, audit.Write{Action: audit.OperationAction("order", action), ResourceType: "order", ResourceID: ref(id), Request: map[string]any{"operation_key": in.Key, "items": len(in.Lines)},
			After: map[string]any{"status": out.Status, "replacement_id": out.ReplacementID}}, err)
	}
	return out, nil
}

// markPaid records a payment the store received outside a payment provider: the order's first paid
// transition. An order waiting for that payment starts processing.
func (s *Service) markPaid(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record) error {
	payments := o.paymentActions()
	if !payments.markPaid {
		return refuse(409, "not_payable", "A payment cannot be recorded on this order now.")
	}
	if o.draft() {
		form := o.manualForm()
		form.Order.Status = "pending"
		_, err := s.saveManual(ctx, tx, o.store, ManualInput{ID: o.ID, Key: commandKey("draft-paid", o.ID, form.Version).String(), ExpectedVersion: form.Version, Order: form.Order})
		var declined failure
		if errors.As(err, &declined) {
			return refuse(422, "draft_invalid", declined.Error())
		}
		if err != nil {
			return err
		}
		placed, err := load(ctx, q, o.store, o.ID)
		if err != nil {
			return err
		}
		if !placed.paymentActions().markPaid || placed.Currency != o.Currency || rat(placed.TotalAmount).Cmp(rat(o.TotalAmount)) != 0 {
			return refuse(409, "draft_changed", "Prices or payment terms changed. Save the draft and review the order before recording payment.")
		}
		o = placed
	}
	state := o.OrderState
	if state == "pending" || state == "on-hold" {
		state = "processing"
	}
	now := s.now()
	n, err := q.AdminMarkOrderPaid(ctx, sqlc.AdminMarkOrderPaidParams{At: stamp(now), OrderState: state, ID: o.ID})
	if err != nil {
		return err
	}
	if n != 1 {
		return errStale()
	}
	if payments.balance != "" {
		err = companyPaymentNote(ctx, q, o, "company_balance_received", "Company balance received", payments.balance, "paid")
	} else {
		_, err = systemNote(ctx, q, o.ID, false, "Payment recorded by the merchant.", "paid", "payment_recorded", nil)
	}
	if err != nil {
		return err
	}
	if err := platformevents.Publish(ctx, tx, "order.paid", 0, o.ID); err != nil {
		return err
	}
	// A test payment never tells the merchant's ad platform of a purchase.
	if o.PaymentMethod == "merqa_test" {
		return nil
	}
	// The conversion context checkout left pending is completed by the first paid transition, once, and
	// its event is published under the receipt's key in this same transaction (jobs README "Native Meta
	// Purchase delivery").
	events, err := q.AdminCompleteOrderConversion(ctx, o.ID)
	if err != nil {
		return err
	}
	if len(events) == 0 {
		return nil
	}
	store, err := q.InstanceID(ctx)
	if err != nil {
		return err
	}
	for _, event := range events {
		envelope, err := json.Marshal(map[string]any{"id": event, "store_id": store, "version": 1, "type": "order.conversion", "time": now.UTC(), "origin": "platform",
			"resource": map[string]string{"kind": "order", "id": ref(o.ID)}})
		if err != nil {
			return err
		}
		if err := eventbus.PublishTx(ctx, tx, eventbus.Topic, event.String(), envelope, s.deps.Logger); err != nil {
			return err
		}
	}
	return nil
}

// cancelOperation closes an order, first recording the refund of a payment the store took itself.
// A payment a provider captured is refunded on its own (the ledger moves that money) before the order closes.
func (s *Service) cancelOperation(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record, in OperationInput) error {
	if !allowed(o.OrderState, "cancelled") {
		return refuse(409, "order_closed", "An order that is "+o.OrderState+" cannot be cancelled.")
	}
	refund := in.Cancel.RefundAmount
	switch {
	case refund != "" && !o.holdsFunds():
		return refuse(422, "not_refundable", "This order holds no payment to refund.")
	case refund != "" && !o.offline():
		return refuse(409, "order_paid", "This order was paid through a payment provider. Refund it first, then cancel it.")
	case refund != "":
		if err := s.recordRefund(ctx, tx, q, o, RefundInput{Amount: refund, Reason: in.Reason}); err != nil {
			return err
		}
	case o.holdsFunds():
		return refuse(409, "order_paid", "This order holds a payment. Cancel it with a refund, or refund it first.")
	}
	return s.cancel(ctx, tx, q, o, in.Cancel.Restock, in.Reason, in.Cancel.NotifyCustomer)
}
