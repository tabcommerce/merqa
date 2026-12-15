package orders

import (
	"context"
	"encoding/json"
	"errors"
	"net/mail"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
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
	row, err := sqlc.New(s.deps.DB).AdminOrderNoteEmail(ctx, sqlc.AdminOrderNoteEmailParams{OrderID: order, ID: note})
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

// Resent says where the stored copy was queued.
type Resent struct {
	To string `json:"to"`
}

// ResendEmail would queue the stored copy again. The API has no mail queue of its own to hand a kept
// copy to, so a valid request for a kept email is refused rather than reported as sent.
func (s *Service) ResendEmail(ctx context.Context, actor audit.Actor, order, note int64, in ResendInput, staffEmail string) (Resent, error) {
	if _, err := uuid.Parse(in.Key); err != nil || order < 1 || note < 1 || (in.Recipient != "customer" && in.Recipient != "me") {
		return Resent{}, ErrOperationInvalid
	}
	if in.Recipient == "me" && !PlainAddress(staffEmail) {
		return Resent{}, ErrOperationInvalid
	}
	_, err := s.Email(ctx, actor.StoreID, order, note)
	if err == nil {
		err = refuse(422, "order_mail_unsupported", "Sending a kept email again is not available for this store yet.")
	}
	s.audit(ctx, actor, audit.Write{Action: "order.email_resend", ResourceType: "order", ResourceID: ref(order), Request: map[string]any{"note_id": note, "recipient": in.Recipient, "key": in.Key}}, err)
	return Resent{}, err
}
