package orders

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/notifications"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/business"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/platform/email"
)

var invoiceHost = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// invoiceCheckout is shared by the snapshot, preview and locked send. A draft
// gets no shareable capability until it has passed normal order placement.
func (o *record) invoiceCheckout(ctx context.Context, q *sqlc.Queries, placing bool) (link string, eligible bool, err error) {
	draft := o.Source == "admin" && o.draft()
	if (!draft && o.OrderState != "pending" && o.OrderState != "failed") || o.FundsState != "unpaid" || o.PaidAt.Valid || o.CancelledAt.Valid ||
		len(o.FulfillmentHolds) > 0 || len(o.refunds) > 0 || o.StockState == "released" || !o.offline() || rat(o.TotalAmount).Sign() <= 0 ||
		len(o.lines) == 0 || o.OrderKey == "" || o.PaymentMethod == "merqa_stripe" || o.PaymentMethod == "merqa_paypal" ||
		(o.CustomerID == 0 && !PlainAddress(address(o.BillingAddress).Email)) {
		return "", false, nil
	}
	if string(o.BusinessPurchase) != "{}" {
		p := business.Snapshot(o.BusinessPurchase)
		if p == nil || o.CustomerID == 0 || p.Review || p.Terms != 0 || p.DepositPercent != 0 || p.DepositReceived || p.DepositAmount != "" || p.BalanceAmount != "" {
			return "", false, nil
		}
	}
	const path = "/checkouts/pay"
	query := url.Values{"key": {o.OrderKey}}
	if route, _, ok := storefront.ParseRoute(path, query); !ok || route.Key != o.OrderKey {
		return "", false, nil
	}
	page, err := q.AdminInvoiceCheckout(ctx, o.ID)
	if err != nil {
		return "", false, err
	}
	stripe := page.Stripe && o.PaymentMethod == "" && o.Source == "admin" && (draft || o.OrderState == "pending")
	if page.Subscription || (!page.Offline && !page.Cod && !stripe) || len(page.Host) > 253 || !invoiceHost.MatchString(page.Host) || page.Host == "starter.invalid" {
		return "", false, nil
	}
	if draft && !placing {
		return "", true, nil
	}
	return "https://" + page.Host + path + "?" + query.Encode(), true, nil
}

func (s *Service) invoiceOrder(ctx context.Context, store uuid.UUID, id int64, placing, customersRead bool) (*record, string, error) {
	q := sqlc.New(s.deps.DB)
	o, err := load(ctx, q, store, id)
	if err != nil {
		return nil, "", err
	}
	if o.draft() && o.CustomerID != 0 && !customersRead {
		return nil, "", refuse(403, "permission_required", "This draft requires access to customers.")
	}
	link, ok, err := o.invoiceCheckout(ctx, q, placing)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "", refuse(409, "not_payable", "This order cannot be paid at checkout now.")
	}
	return o, link, nil
}

func (s *Service) PreviewInvoice(ctx context.Context, store uuid.UUID, id int64, message string, customersRead bool, mail *notifications.Service) (domain.Rendered, error) {
	_, link, err := s.invoiceOrder(ctx, store, id, false, customersRead)
	if err != nil {
		return domain.Rendered{}, err
	}
	return mail.InvoicePreview(ctx, store, id, message, link)
}

type invoiceReceipt struct {
	Action  string           `json:"action"`
	Outcome OperationOutcome `json:"outcome"`
}

func readInvoice(ctx context.Context, q *sqlc.Queries, store, key uuid.UUID, want []byte) (OperationOutcome, bool, error) {
	row, found, err := replayed(ctx, q, store, key, operation, want)
	if err != nil || !found {
		return OperationOutcome{}, false, err
	}
	var saved invoiceReceipt
	if err = json.Unmarshal(row.Response, &saved); err != nil {
		return OperationOutcome{}, false, err
	}
	saved.Outcome.Status = row.Status
	return saved.Outcome, true, nil
}

// The audit log classifies an unreachable external service as unknown.
// Keep provider errors, addresses and rendered content out of that log.
type unconfirmedInvoice struct{}

func (unconfirmedInvoice) Error() string { return "Invoice delivery was not confirmed." }
func (unconfirmedInvoice) Unwrap() error { return adminerr.ErrUnreachable }

func invoiceAuditError(out OperationOutcome, err error) error {
	switch {
	case err != nil:
		return errors.New("Invoice request could not be completed.")
	case out.Status == "failed":
		return errors.New("The provider did not accept the invoice.")
	case out.Status == "unknown":
		return unconfirmedInvoice{}
	default:
		return nil
	}
}

// SendInvoice renders first, then commits placement and the send claim together.
// A lost provider reply must never let a retry submit the same message again.
func (s *Service) SendInvoice(ctx context.Context, actor audit.Actor, id int64, in OperationInput, customersRead bool, mail *notifications.Service) (out OperationOutcome, err error) {
	if _, e := uuid.Parse(in.Key); e != nil || id < 1 || !operationVersion.MatchString(in.ExpectedVersion) {
		return out, ErrOperationInvalid
	}
	defer func() {
		s.audit(ctx, actor, audit.Write{Action: audit.OperationAction("order", "invoice"), ResourceType: "order", ResourceID: ref(id), Request: map[string]any{"operation_key": in.Key}, After: map[string]any{"status": out.Status}}, invoiceAuditError(out, err))
	}()
	if !PlainAddress(in.To) || len(in.Bcc) > 5 || utf8.RuneCountInString(in.CustomMessage) > 5000 || strings.ContainsRune(in.CustomMessage, 0) || in.Cancel != nil || in.State != "" || len(in.Lines) != 0 || in.Reason != "" || in.Note != "" {
		return out, ErrOperationInvalid
	}
	store := actor.StoreID
	key := commandKey(operation, id, in.Key)
	want := digest(operationRequest{Action: "invoice", Input: in})
	q := sqlc.New(s.deps.DB)
	if first, found, e := readInvoice(ctx, q, store, key, want); found || e != nil {
		return first, e
	}
	sender, err := mail.OrderMailSender(ctx, store, actor.UserID)
	if err != nil {
		return out, err
	}
	addresses := []string{strings.ToLower(in.To)}
	for _, bcc := range in.Bcc {
		if !PlainAddress(bcc) || !sender.BccAllowed(bcc) {
			return out, refuse(422, "bcc_not_allowed", "Bcc can only be the store's sender address or your own email.")
		}
		addresses = append(addresses, strings.ToLower(bcc))
	}
	o, link, err := s.invoiceOrder(ctx, store, id, true, customersRead)
	if err != nil {
		return out, err
	}
	if o.token() != in.ExpectedVersion {
		if first, found, e := readInvoice(ctx, q, store, key, want); found || e != nil {
			return first, e
		}
		return out, errStale()
	}
	letter, err := mail.InvoicePreview(ctx, store, id, in.CustomMessage, link)
	if err != nil {
		return out, err
	}
	var claimed bool
	err = s.lockedTx(ctx, store, id, func(tx pgx.Tx, q *sqlc.Queries, current *record) error {
		if first, found, e := readInvoice(ctx, q, store, key, want); found || e != nil {
			out = first
			return e
		}
		if current.token() != in.ExpectedVersion {
			return errStale()
		}
		if suppressed, e := q.AdminOrderMailSuppressed(ctx, addresses); e != nil {
			return e
		} else if suppressed {
			return refuse(409, "recipient_suppressed", "A recipient has a permanent bounce. Check the addresses before sending.")
		}
		if current.draft() {
			if e := s.placeInvoiceDraft(ctx, tx, q, current); e != nil {
				return e
			}
			placed, e := load(ctx, q, store, id)
			if e != nil {
				return e
			}
			current = placed
		}
		actual, ok, e := current.invoiceCheckout(ctx, q, false)
		if e != nil {
			return e
		}
		if !ok || actual != link || current.draft() {
			return errStale()
		}
		out = OperationOutcome{ID: id, Key: in.Key, Status: "unknown", Message: "Invoice delivery is unconfirmed. Check with the provider before sending again."}
		if o.draft() {
			out.Message = "The order was created and is unpaid. " + out.Message
		}
		if e := receipt(ctx, q, store, id, key, operation, want, out.Status, invoiceReceipt{"invoice", out}); e != nil {
			return e
		}
		claimed = true
		return sender.Claim(ctx, q, id, key, "customer_invoice")
	})
	if err != nil {
		return OperationOutcome{}, err
	}
	if !claimed {
		return out, nil
	}
	result := sender.Send(ctx, key, in.To, in.Bcc, letter)
	final := out
	switch result.Status {
	case "accepted":
		final.Status, final.Message = "saved", ""
	case "failed":
		final.Status, final.Message = "failed", "The email provider did not accept the invoice."
		if o.draft() {
			final.Message = "The order was created and is unpaid. " + final.Message
		}
	}
	// Even if the browser disconnected, persist the provider's actual answer.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if e := s.finishInvoice(finish, key, final, result, in, letter); e != nil {
		s.deps.Logger.ErrorContext(finish, "invoice outcome not recorded", "order_id", id, "event_id", key)
		return out, nil
	}
	return final, nil
}

func (s *Service) placeInvoiceDraft(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record) error {
	form := o.manualForm()
	form.Order.Status = "pending"
	// Validate the rendered order data again after pricing and reservation. A
	// changed offer must be reviewed before either placement or delivery.
	before, err := q.NotificationMailContext(ctx, sqlc.NotificationMailContextParams{OrderID: o.ID})
	if err != nil {
		return err
	}
	_, err = s.saveManual(ctx, tx, o.store, ManualInput{ID: o.ID, Key: commandKey("draft-invoice", o.ID, form.Version).String(), ExpectedVersion: form.Version, Order: form.Order})
	var declined failure
	if errors.As(err, &declined) {
		return refuse(422, "draft_invalid", declined.Error())
	}
	if err != nil {
		return err
	}
	after, err := q.NotificationMailContext(ctx, sqlc.NotificationMailContextParams{OrderID: o.ID})
	if err != nil {
		return err
	}
	if !bytes.Equal(before.Vars, after.Vars) {
		return refuse(409, "draft_changed", "The draft changed. Save and review it before sending the invoice.")
	}
	return nil
}

func (s *Service) finishInvoice(ctx context.Context, key uuid.UUID, out OperationOutcome, result email.Result, in OperationInput, letter domain.Rendered) error {
	return pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		response, err := json.Marshal(invoiceReceipt{"invoice", out})
		if err != nil {
			return err
		}
		n, err := q.AdminFinishInvoice(ctx, sqlc.AdminFinishInvoiceParams{Status: out.Status, Response: response, IntentKey: key, OrderID: out.ID})
		if err != nil {
			return err
		}
		if n != 1 {
			return errStale()
		}
		return recordOrderMail(ctx, q, key, out.ID, result, NoteEmail{Template: "customer_invoice", To: []string{in.To}, Bcc: in.Bcc, Subject: letter.Subject}, letter.HTML)
	})
}

// The delivery status and its private timeline copy commit with the command receipt.
func recordOrderMail(ctx context.Context, q *sqlc.Queries, key uuid.UUID, order int64, result email.Result, envelope NoteEmail, html string) error {
	prefix := "resend_"
	if envelope.Template == "customer_invoice" {
		prefix = "invoice_"
	}
	reason := map[string]string{"failed": prefix + "rejected", "unknown": prefix + "unconfirmed"}[result.Status]
	n, err := q.AdminOrderMailDelivery(ctx, sqlc.AdminOrderMailDeliveryParams{State: result.Status, ProviderID: result.ID, Reason: reason, EventID: key})
	if err != nil {
		return err
	}
	if n != 1 {
		return errStale()
	}
	if result.Status != "accepted" {
		return nil
	}
	meta, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	return q.AdminOrderMailNote(ctx, sqlc.AdminOrderMailNoteParams{OrderID: order, EventID: key, Envelope: meta, Html: html})
}
