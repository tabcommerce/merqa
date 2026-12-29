package orders

import (
	"context"
	"encoding/json"
	"errors"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/notifications"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	domain "tabcommerce.io/domain/notifications"
)

// ErrEmailNotFound: the note keeps no email, or belongs to another order.
var ErrEmailNotFound = errors.New("this email is not kept on the order")

// PlainAddress is one bare email address (no display name, no list).
func PlainAddress(value string) bool {
	if value == "" || len(value) > 254 || strings.ContainsAny(value, "\r\n,;<>\" ") {
		return false
	}
	parsed, err := mail.ParseAddress(value)
	return err == nil && parsed.Name == "" && parsed.Address == value
}

// SentEmail is the copy of an email kept on an order note (order-operations.md "Order emails in the timeline").
type SentEmail struct {
	Template string   `json:"template"`
	To       []string `json:"to"`
	Bcc      []string `json:"bcc"`
	Subject  string   `json:"subject"`
	HTML     string   `json:"html"`
}

// noteEmail reads the envelope a note keeps of the email it records; nil for any other note.
func noteEmail(raw []byte) *NoteEmail {
	var e NoteEmail
	if len(raw) == 0 || json.Unmarshal(raw, &e) != nil || (e.Template == "" && e.Subject == "" && len(e.To) == 0) {
		return nil
	}
	if e.To == nil {
		e.To = []string{}
	}
	if e.Bcc == nil {
		e.Bcc = []string{}
	}
	return &e
}

// Email reads the copy kept on a note of the order.
func (s *Service) Email(ctx context.Context, store uuid.UUID, order, note int64) (SentEmail, error) {
	if order < 1 || note < 1 {
		return SentEmail{}, ErrEmailNotFound
	}
	return storedEmail(ctx, sqlc.New(s.deps.DB), order, note)
}

func storedEmail(ctx context.Context, q *sqlc.Queries, order, note int64) (SentEmail, error) {
	row, err := q.AdminOrderNoteEmail(ctx, sqlc.AdminOrderNoteEmailParams{OrderID: order, ID: note})
	if errors.Is(err, pgx.ErrNoRows) {
		return SentEmail{}, ErrEmailNotFound
	}
	if err != nil {
		return SentEmail{}, err
	}
	envelope := noteEmail(row.EmailMeta)
	if envelope == nil {
		return SentEmail{}, ErrEmailNotFound
	}
	return SentEmail{Template: envelope.Template, To: envelope.To, Bcc: envelope.Bcc, Subject: envelope.Subject, HTML: row.EmailHtml}, nil
}

// ResendInput: to the order's billing email (customer) or to the acting staff member (me, whose address the caller supplies).
type ResendInput struct {
	Key       string `json:"key" format:"uuid"`
	Recipient string `json:"recipient" enum:"customer,me"`
}

// Resent says where the provider accepted the stored letter.
type Resent struct {
	To string `json:"to"`
}

func resendResult(out Resent, status string) (Resent, error) {
	switch status {
	case "saved":
		return out, nil
	case "failed":
		return Resent{}, refuse(409, "order_mail_failed", "The provider did not accept this email.")
	default:
		return Resent{}, refuse(503, "order_mail_unconfirmed", "Check with the provider before sending another copy.")
	}
}

// ResendEmail claims the exact copy and destination before contacting the provider.
// Replaying an uncertain submission never starts a second delivery.
func (s *Service) ResendEmail(ctx context.Context, actor audit.Actor, order, note int64, in ResendInput, mail *notifications.Service) (out Resent, err error) {
	if _, e := uuid.Parse(in.Key); e != nil || order < 1 || note < 1 || (in.Recipient != "customer" && in.Recipient != "me") {
		return out, ErrOperationInvalid
	}
	const action = "order.email_resend"
	defer func() {
		s.audit(ctx, actor, audit.Write{Action: action, ResourceType: "order", ResourceID: ref(order), Request: map[string]any{"note_id": note, "recipient": in.Recipient, "key": in.Key}}, err)
	}()
	key := commandKey(action, order, in.Key)
	want := digest([]string{ref(note), in.Recipient, actor.UserID.String(), actor.IntegrationID.String()})
	sender, err := mail.OrderMailSender(ctx, actor.StoreID, actor.UserID)
	if err != nil {
		return out, err
	}
	var letter SentEmail
	var prior string
	err = s.locked(ctx, actor.StoreID, order, func(q *sqlc.Queries, o *record) error {
		row, found, e := replayed(ctx, q, actor.StoreID, key, action, want)
		if e != nil {
			return e
		}
		if found {
			prior = row.Status
			return json.Unmarshal(row.Response, &out)
		}
		letter, e = storedEmail(ctx, q, order, note)
		if e != nil {
			return e
		}
		if !domain.LocalizedOrderTemplate(letter.Template) || !strings.HasPrefix(letter.Template, "customer_") || letter.Template == "customer_code" || letter.Template == "customer_invoice" || letter.HTML == "" {
			return refuse(409, "order_mail_unsupported", "Review the current order before sending a new message.")
		}
		out.To = address(o.BillingAddress).Email
		if in.Recipient == "me" {
			out.To = sender.StaffEmail
		}
		if !PlainAddress(out.To) {
			return ErrOperationInvalid
		}
		if blocked, e := q.AdminOrderMailSuppressed(ctx, []string{strings.ToLower(out.To)}); e != nil {
			return e
		} else if blocked {
			return refuse(409, "recipient_suppressed", "Check the recipient address before sending.")
		}
		if e := receipt(ctx, q, actor.StoreID, order, key, action, want, "unknown", out); e != nil {
			return e
		}
		return sender.Claim(ctx, q, order, key, letter.Template)
	})
	if err != nil {
		return Resent{}, err
	}
	if prior != "" {
		return resendResult(out, prior)
	}
	result := sender.Send(ctx, key, out.To, nil, domain.Rendered{Subject: letter.Subject, HTML: letter.HTML})
	status := result.Status
	if status == "accepted" {
		status = "saved"
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err = pgx.BeginFunc(finish, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		n, e := q.AdminFinishOrderResend(finish, sqlc.AdminFinishOrderResendParams{OrderID: order, IntentKey: key, Status: status})
		if e != nil {
			return e
		}
		if n != 1 {
			return errStale()
		}
		return recordOrderMail(finish, q, key, order, result, NoteEmail{Template: letter.Template, To: []string{out.To}, Subject: letter.Subject}, letter.HTML)
	})
	if err != nil {
		s.deps.Logger.ErrorContext(finish, "order copy delivery not recorded", "order_id", order, "event_id", key)
		status = "unknown"
	}
	return resendResult(out, status)
}
