// Package orders works the store's own orders in PostgreSQL: list and detail,
// status, notes, shipments, manual orders and refunds (PRD FR-05).
//
// An order has three independent axes. order_state is the lifecycle the
// merchant moves (pending, on-hold, processing, completed, cancelled; failed
// and checkout-draft come from checkout and the Admin's draft). funds_state
// is what happened to the money (unpaid, paid for a payment the store took
// itself, captured for a payment provider, partially_refunded, refunded).
// stock_state says whether the order holds stock (none, reduced, released).
//
// Every write runs in one transaction behind the order's row lock, bumps the
// order's version when it changes what the order is, and is audited. A write
// that carries an idempotency key leaves a receipt, so a repeat answers the
// first result and a different request under the same key is refused.
// Payment providers are never called here: a refund of provider-captured
// funds is handed to the payment ledger (PaymentLedger) outside any
// transaction.
package orders

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/platformevents"
)

var (
	ErrNotFound                 = errors.New("order not found")
	ErrNothingRefund            = errors.New("enter an amount to refund")
	ErrUnknownItem              = errors.New("a refunded item is not on this order")
	ErrTooManyRefunds           = errors.New("more items refunded than are left to refund")
	ErrRefundTooMuch            = errors.New("the refund is more than what is left of the payment")
	ErrCommittedOrderUnreadable = errors.New("The change was saved, but the order could not be read. Reload the order; do not submit the change again.")
)

// Refusal is a request the store declines for a reason the caller can act on:
// Status is the HTTP status and Code the API's error code.
type Refusal struct {
	Status  int
	Code    string
	Message string
}

func (e *Refusal) Error() string { return e.Code + ": " + e.Message }

func refuse(status int, code, message string) error {
	return &Refusal{Status: status, Code: code, Message: message}
}

// errStale: the order changed since the caller read the version it sent.
func errStale() error {
	return refuse(409, "edit_conflict", "This order was changed elsewhere since you opened it. Reload it, then make your change again.")
}

// errKeyReused: the idempotency key already belongs to a different request.
func errKeyReused() error {
	return refuse(409, "idempotency_conflict", "This key belongs to a different request.")
}

// unavailable is the answer of a capability the store has no record to keep in yet.
func unavailable(message string) error { return refuse(409, "capability_unavailable", message) }

// Statuses the Admin can set by hand. refunded follows from refunds;
// failed and checkout-draft come from checkout.
var SettableStatuses = []string{"pending", "processing", "on-hold", "completed", "cancelled"}

type auditRecorder interface {
	Record(context.Context, audit.Actor, audit.Write, error)
}

type Deps struct {
	DB    *pgxpool.Pool
	Audit auditRecorder
	// Ledger refunds provider-captured funds; nil while the store has no payment ledger wired, which
	// refuses those refunds and leaves every other order operation working.
	Ledger PaymentLedger
	// Logger receives event-publishing diagnostics; nil uses the default logger.
	Logger *slog.Logger
	// Now is the clock; nil uses time.Now.
	Now func() time.Time
}

type Service struct {
	deps Deps
}

func New(deps Deps) *Service {
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	return &Service{deps: deps}
}

func (s *Service) now() time.Time {
	if s.deps.Now != nil {
		return s.deps.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) audit(ctx context.Context, actor audit.Actor, w audit.Write, err error) {
	if s.deps.Audit != nil {
		s.deps.Audit.Record(ctx, actor, w, err)
	}
}

func stamp(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func ref(id int64) string { return strconv.FormatInt(id, 10) }

// versionToken is the opaque form of an order's version the API hands out and takes back: 64 hex
// characters that name one order at one version.
func versionToken(id, version int64) string {
	sum := sha256.Sum256([]byte("order\x00" + ref(id) + "\x00" + ref(version)))
	return hex.EncodeToString(sum[:])
}

var keySpace = uuid.MustParse("5e2f7c1a-6d0b-4a53-9a0e-0d1c1f6b7a11")

// commandKey is the receipt key of a caller's idempotency key: bound to the action and the order, so
// one key reused elsewhere is another command.
func commandKey(action string, order int64, key string) uuid.UUID {
	return uuid.NewSHA1(keySpace, []byte(action+"\x00"+ref(order)+"\x00"+key))
}

func digest(v any) []byte {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return sum[:]
}

// replayed reads what key already answered. found is false for a new command; a key first used for
// a different request is refused.
func replayed(ctx context.Context, q *sqlc.Queries, store, key uuid.UUID, action string, want []byte) (sqlc.AdminOrderReceiptRow, bool, error) {
	row, err := q.AdminOrderReceipt(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, false, nil
	}
	if err != nil {
		return row, false, err
	}
	if row.Action != action || string(row.IntentDigest) != string(want) {
		return row, false, errKeyReused()
	}
	return row, true, nil
}

func receipt(ctx context.Context, q *sqlc.Queries, store uuid.UUID, order int64, key uuid.UUID, action string, want []byte, status string, response any) error {
	raw, err := json.Marshal(response)
	if err != nil {
		return err
	}
	return q.AdminInsertOrderReceipt(ctx, sqlc.AdminInsertOrderReceiptParams{OrderID: order, IntentKey: key, Action: action,
		IntentDigest: want, Status: status, Response: raw})
}

// note adds a line to the order's timeline. A non-empty event records the same event once.
func note(ctx context.Context, q *sqlc.Queries, store uuid.UUID, order int64, kind, author string, visible bool, body, event string) (int64, error) {
	return writeNote(ctx, q, order, kind, author, visible, body, event, "", nil)
}

func systemNote(ctx context.Context, q *sqlc.Queries, order int64, visible bool, body, event, kind string, params map[string]string) (int64, error) {
	return writeNote(ctx, q, order, "system", "", visible, body, event, kind, params)
}

func writeNote(ctx context.Context, q *sqlc.Queries, order int64, kind, author string, visible bool, body, event, noteKind string, params map[string]string) (int64, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return 0, err
	}
	return q.AdminInsertOrderNote(ctx, sqlc.AdminInsertOrderNoteParams{OrderID: order, AuthorKind: kind, AuthorName: author,
		Kind: noteKind, Params: raw, CustomerVisible: visible, Body: body, EventKey: pgtype.Text{String: event, Valid: event != ""}})
}

// locked opens a transaction behind the order's row lock and hands fn the order as it is now.
func (s *Service) locked(ctx context.Context, store uuid.UUID, id int64, fn func(q *sqlc.Queries, o *record) error) error {
	return s.lockedTx(ctx, store, id, func(_ pgx.Tx, q *sqlc.Queries, o *record) error { return fn(q, o) })
}

// lockedTx is locked for a write that also publishes an event in the order's transaction.
func (s *Service) lockedTx(ctx context.Context, store uuid.UUID, id int64, fn func(tx pgx.Tx, q *sqlc.Queries, o *record) error) error {
	return pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.AdminLockOrder(ctx, id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		o, err := load(ctx, q, store, id)
		if err != nil {
			return err
		}
		return fn(tx, q, o)
	})
}

type ListQuery struct {
	CompanyID, CompanyLocationID int64
	Page                         int
	PerPage                      int
	Search                       string
	// Status is one status or "" for all (except the Admin's unfinished drafts).
	Status     string
	CustomerID int64
}

// Page says how many orders a list matched. With More set, more orders match
// than Total: the list counts a bounded distance past the page it returns.
type Page struct {
	Total int
	More  bool
}

func (s *Service) List(ctx context.Context, storeID uuid.UUID, q ListQuery) ([]OrderSummary, Page, error) {
	rows, total, more, err := s.page(ctx, storeID, filter{
		company: q.CompanyID, companyLocation: q.CompanyLocationID,
		page: q.Page, perPage: q.PerPage, search: q.Search, status: q.Status, customer: q.CustomerID,
	})
	if err != nil {
		return nil, Page{}, err
	}
	out := make([]OrderSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, summary(r))
	}
	return out, Page{Total: total, More: more}, nil
}

// Get loads the order with its refunds, notes and shipments.
func (s *Service) Get(ctx context.Context, storeID uuid.UUID, id int64) (Order, error) {
	q := sqlc.New(s.deps.DB)
	o, err := load(ctx, q, storeID, id)
	if err != nil {
		return Order{}, err
	}
	return o.detail(ctx, q, storeID)
}

func (s *Service) readAfterWrite(ctx context.Context, store uuid.UUID, id int64) (Order, error) {
	order, err := s.Get(ctx, store, id)
	if err != nil {
		return Order{}, ErrCommittedOrderUnreadable
	}
	return order, nil
}

// transitions is the lifecycle the merchant may move by hand. Cancelled and refunded are final: a
// cancelled order gave its stock back, so it is not reopened.
var transitions = map[string][]string{
	"pending":    {"on-hold", "processing", "completed", "cancelled"},
	"on-hold":    {"pending", "processing", "completed", "cancelled"},
	"processing": {"on-hold", "completed", "cancelled"},
	"completed":  {"processing"},
	"failed":     {"pending", "cancelled"},
}

func allowed(from, to string) bool {
	for _, next := range transitions[from] {
		if next == to {
			return true
		}
	}
	return false
}

// SetStatus moves the order's lifecycle. It never moves money: recording a payment and refunding are
// their own operations. Cancelling returns the order's stock and is refused while the order still
// holds a payment or a shipment.
func (s *Service) SetStatus(ctx context.Context, actor audit.Actor, id int64, status string) (Order, error) {
	return s.SetStatusAt(ctx, actor, id, "", status)
}

// SetStatusAt checks the caller's observed state under the same lock as the transition.
// The interactive Admin uses an empty expectation for its existing transition command.
func (s *Service) SetStatusAt(ctx context.Context, actor audit.Actor, id int64, expected, status string) (Order, error) {
	var before string
	err := s.lockedTx(ctx, actor.StoreID, id, func(tx pgx.Tx, q *sqlc.Queries, o *record) error {
		before = o.OrderState
		if expected != "" && before != expected {
			return errStale()
		}
		if o.OrderState == status {
			return nil
		}
		if !allowed(o.OrderState, status) || o.awaitingCardDeposit() && status != "cancelled" {
			return refuse(409, "status_transition_refused", "An order that is "+o.OrderState+" cannot be set to "+status+".")
		}
		if status == "completed" && len(o.FulfillmentHolds) > 0 {
			return shippable(o)
		}
		if status == "cancelled" {
			if o.holdsFunds() {
				return refuse(409, "order_paid", "This order holds a payment. Refund it, or cancel it with the cancel operation, before closing it.")
			}
			return s.cancel(ctx, tx, q, o, true, "", false)
		}
		_, err := q.AdminSetOrderState(ctx, sqlc.AdminSetOrderStateParams{OrderState: status, StockState: o.StockState, At: stamp(s.now()), ID: id})
		if err != nil {
			return err
		}
		// A provider-backed completion is published by the payment ledger.
		if status == "completed" && (o.offline() || o.companyCard() && o.FundsState == "unpaid") {
			if err := platformevents.Publish(ctx, tx, "order.fulfilled", 0, id); err != nil {
				return err
			}
		}
		_, err = systemNote(ctx, q, id, false, "Status changed from "+o.OrderState+" to "+status+".", "", "status_changed", map[string]string{"from": o.OrderState, "to": status})
		return err
	})
	s.audit(ctx, actor, audit.Write{
		Action: "order.set_status", ResourceType: "order", ResourceID: ref(id), Request: map[string]any{"status": status},
		Before: map[string]any{"status": before}, After: map[string]any{"status": status},
	}, err)
	if err != nil {
		return Order{}, err
	}
	return s.readAfterWrite(ctx, actor.StoreID, id)
}

// cancel closes the order behind its lock: shipments must be gone, and with restock the stock the
// order still holds goes back to the balances it came from.
func (s *Service) cancel(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record, restock bool, reason string, visible bool) error {
	if o.awaitingCardDeposit() && o.OrderState != "failed" {
		return refuse(409, "not_payable", "Wait for the company deposit payment to finish before cancelling.")
	}
	if o.paymentActions().held {
		return refuse(409, "order_paid", "Record the return of the company deposit before cancelling this order.")
	}
	if err := platformevents.Publish(ctx, tx, "order.cancelled", 0, o.ID); err != nil {
		return err
	}

	if len(o.fulfillments) > 0 {
		return refuse(409, "order_shipped", "Delete this order's shipments before cancelling it.")
	}
	stock := o.StockState
	if restock && o.StockState == "reduced" {
		if err := restockCancellation(ctx, tx, q, o); err != nil {
			return err
		}
		stock = "released"
	}
	if _, err := q.AdminSetOrderState(ctx, sqlc.AdminSetOrderStateParams{OrderState: "cancelled", StockState: stock, At: stamp(s.now()), ID: o.ID}); err != nil {
		return err
	}
	body := "Order cancelled."
	if reason != "" {
		body = "Order cancelled: " + reason
	}
	_, err := systemNote(ctx, q, o.ID, visible, body, "cancelled", "cancelled", map[string]string{"reason": reason})
	return err
}

// AddNote adds a private note, or with toCustomer one the customer sees on their order. A key makes
// the note idempotent.
func (s *Service) AddNote(ctx context.Context, actor audit.Actor, id int64, text string, toCustomer bool, key string) (Order, error) {
	if _, err := s.AppendNote(ctx, actor, id, text, toCustomer, key); err != nil {
		return Order{}, err
	}
	return s.readAfterWrite(ctx, actor.StoreID, id)
}

// AppendNote returns just the committed timeline entry. Its identity comes
// from the insert or its event key, never a search for matching text.
func (s *Service) AppendNote(ctx context.Context, actor audit.Actor, id int64, text string, toCustomer bool, key string) (OrderNote, error) {
	var saved OrderNote
	err := s.locked(ctx, actor.StoreID, id, func(q *sqlc.Queries, _ *record) error {
		event := ""
		if key != "" {
			event = "note:" + key
		}
		created, err := note(ctx, q, actor.StoreID, id, "staff", "", toCustomer, text, event)
		if err != nil {
			return err
		}
		row, err := q.AdminSavedOrderNote(ctx, sqlc.AdminSavedOrderNoteParams{OrderID: id, NoteID: created, EventKey: event})
		if err != nil {
			return err
		}
		if row.Body != text || row.CustomerVisible != toCustomer {
			return refuse(409, "note_conflict", "This key was used for a different note.")
		}
		saved = OrderNote{ID: row.ID, Text: row.Body, Author: author("staff", row.AuthorName), CustomerNote: row.CustomerVisible, DateCreated: gmt(row.CreatedAt)}
		return nil
	})
	s.audit(ctx, actor, audit.Write{
		Action: "order.add_note", ResourceType: "order", ResourceID: ref(id), Request: map[string]any{"note": text, "customer_note": toCustomer},
	}, err)
	if err != nil {
		return OrderNote{}, err
	}
	return saved, nil
}

// SetCustomerNote updates the checkout/order note, independently of timeline notes.
func (s *Service) SetCustomerNote(ctx context.Context, actor audit.Actor, id int64, text string) (Order, error) {
	var before string
	err := s.locked(ctx, actor.StoreID, id, func(q *sqlc.Queries, o *record) error {
		before = o.CustomerNote
		_, err := q.AdminSetOrderCustomerNote(ctx, sqlc.AdminSetOrderCustomerNoteParams{CustomerNote: text, At: stamp(s.now()), ID: id})
		return err
	})
	s.audit(ctx, actor, audit.Write{
		Action: "order.update_customer_note", ResourceType: "order", ResourceID: ref(id), Request: map[string]any{"customer_note": text},
		Before: map[string]any{"customer_note": before}, After: map[string]any{"customer_note": text},
	}, err)
	if err != nil {
		return Order{}, err
	}
	return s.readAfterWrite(ctx, actor.StoreID, id)
}

// ServiceRequestDecision records a customer-visible response without moving money.
type ServiceRequestDecision struct {
	ExpectedStatus string `json:"expected_status" enum:"requested,approved"`
	Decision       string `json:"decision" enum:"approved,declined"`
	Response       string `json:"response" minLength:"1" maxLength:"1000"`
}

// ResolveServiceRequest answers a customer's return or cancellation request. The store keeps no such
// requests yet (the storefront does not take them), so there is never one to answer.
func (s *Service) ResolveServiceRequest(ctx context.Context, actor audit.Actor, id int64, requestID string, in ServiceRequestDecision) (Order, error) {
	if _, err := load(ctx, sqlc.New(s.deps.DB), actor.StoreID, id); err != nil {
		return Order{}, err
	}
	err := refuse(404, "service_request_not_found", "This order has no such customer request.")
	s.audit(ctx, actor, audit.Write{Action: "order.respond_to_request", ResourceType: "order", ResourceID: ref(id), Request: map[string]any{"request_id": requestID, "decision": in.Decision}}, err)
	return Order{}, err
}
