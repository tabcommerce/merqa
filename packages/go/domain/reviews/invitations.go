package reviews

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Review invitation rules shared by Jobs (automatic invitations and reminders) and the API (manual
// send and resend), product-reviews.md "Invitations, resends and reminders". Every send is a
// delivery operation with a stable opaque identity per store and purchase binding: no order data
// is stored, and a repeat of the same operation is never mailed twice.

const (
	KindInvite   = "invite"
	KindResend   = "resend"
	KindReminder = "reminder"

	// MaxResends is how many times a merchant may send an order's invitation again.
	MaxResends = 2
	// ResendGap is the least time between two emails about the same order.
	ResendGap = 24 * time.Hour
	// MaxReminderDays bounds the reminder delay; 0 turns reminders off.
	MaxReminderDays = 30
	// LinkLifetime is how long an emailed review link works after the order was completed.
	LinkLifetime = 120 * 24 * time.Hour

	TemplateInvitation = "review_invitation"
	TemplateReminder   = "review_reminder"
)

var (
	ErrTooSoon      = errors.New("an email about this order was sent less than a day ago")
	ErrLimit        = errors.New("this order's invitation was already sent again twice")
	ErrUnsubscribed = errors.New("the customer unsubscribed from review emails")
)

// TooSoonError says when the next send is allowed.
type TooSoonError struct{ RetryAt time.Time }

func (e *TooSoonError) Error() string { return ErrTooSoon.Error() }
func (e *TooSoonError) Unwrap() error { return ErrTooSoon }

func operation(store, binding, purpose string) string {
	sum := sha256.Sum256([]byte(store + "\n" + binding + "\n" + purpose))
	return hex.EncodeToString(sum[:])
}

// InviteOperation is the first invitation of a purchase, whether Jobs or the merchant sends it.
func InviteOperation(store, binding string) string {
	return operation(store, binding, "review-invite-v1")
}

// ResendOperation is the merchant's n-th resend (1..MaxResends).
func ResendOperation(store, binding string, n int) string {
	return operation(store, binding, "review-resend-v1-"+strconv.Itoa(n))
}

// ReminderOperation is the single automatic reminder.
func ReminderOperation(store, binding string) string {
	return operation(store, binding, "review-remind-v1")
}

// Operations lists a purchase's operation IDs: invite, resends, reminder.
func Operations(store, binding string) []string {
	out := []string{InviteOperation(store, binding)}
	for n := 1; n <= MaxResends; n++ {
		out = append(out, ResendOperation(store, binding, n))
	}
	return append(out, ReminderOperation(store, binding))
}

// Delivery is one operation's receipt: its state ("" when never attempted) and when it last changed.
type Delivery struct {
	State string
	At    time.Time
}

func (d Delivery) recorded() bool { return d.State != "" }

// sent: the email may have left (accepted, or an outcome nobody can tell any more).
func (d Delivery) sent() bool {
	return d.State == "accepted" || d.State == "unknown" || d.State == "acknowledged"
}

// History is what the platform knows about a purchase's review emails.
type History struct {
	Invite   Delivery
	Resends  []Delivery
	Reminder Delivery
}

// HistoryFrom reads a purchase's history from receipts keyed by operation ID.
func HistoryFrom(store, binding string, receipts map[string]Delivery) History {
	h := History{Invite: receipts[InviteOperation(store, binding)], Reminder: receipts[ReminderOperation(store, binding)]}
	for n := 1; n <= MaxResends; n++ {
		d, ok := receipts[ResendOperation(store, binding, n)]
		if !ok || !d.recorded() {
			break
		}
		h.Resends = append(h.Resends, d)
	}
	return h
}

func (h History) all() []Delivery {
	return append(append([]Delivery{h.Invite}, h.Resends...), h.Reminder)
}

// Unsubscribed: a send found the customer's email opted out.
func (h History) Unsubscribed() bool {
	for _, d := range h.all() {
		if d.State == "suppressed" {
			return true
		}
	}
	return false
}

// LastSent is when the latest email about the order may have left.
func (h History) LastSent() (time.Time, bool) {
	var last time.Time
	found := false
	for _, d := range h.all() {
		if d.sent() && (!found || d.At.After(last)) {
			last, found = d.At, true
		}
	}
	return last, found
}

// NextSend decides a merchant's "send invitation": the first invitation while there was none (or
// it is still being retried), else a resend, at most MaxResends and ResendGap after the last email.
// A failed email does not count as sent.
func NextSend(h History, now time.Time) (string, int, error) {
	if h.Unsubscribed() {
		return "", 0, ErrUnsubscribed
	}
	if !h.Invite.recorded() || h.Invite.State == "retry" {
		return KindInvite, 0, nil
	}
	if n := len(h.Resends); n > 0 && h.Resends[n-1].State == "retry" {
		return KindResend, n, nil
	}
	if len(h.Resends) >= MaxResends {
		return "", 0, ErrLimit
	}
	if last, ok := h.LastSent(); ok && now.Sub(last) < ResendGap {
		return "", 0, &TooSoonError{RetryAt: last.Add(ResendGap)}
	}
	return KindResend, len(h.Resends) + 1, nil
}

// ReminderDue: reminders are on, the first invitation was accepted at least days ago, no reminder
// was sent (one still being retried continues), and the merchant did not send it again in between.
// The caller checks that a product of the order still awaits its review.
func ReminderDue(h History, days int32, now time.Time) bool {
	if days <= 0 || h.Unsubscribed() || h.Invite.State != "accepted" || len(h.Resends) > 0 {
		return false
	}
	if h.Reminder.recorded() && h.Reminder.State != "retry" {
		return false
	}
	return !now.Before(h.Invite.At.Add(time.Duration(days) * 24 * time.Hour))
}

// Status summarizes the first invitation for the merchant: not_sent, sending, sent, failed,
// unknown or unsubscribed.
func (h History) Status() string {
	switch {
	case h.Unsubscribed():
		return "unsubscribed"
	case !h.Invite.recorded():
		return "not_sent"
	case h.Invite.State == "retry":
		return "sending"
	case h.Invite.State == "accepted" || h.Invite.State == "acknowledged":
		return "sent"
	default:
		return h.Invite.State
	}
}

// InvitationMail is the email of one operation: the review link and the unsubscribe link carry the
// same purchase-scoped token.
func InvitationMail(kind string, p Purchase, operationID, origin, token string) (Mail, error) {
	m := Mail{OrderID: p.OrderID, Binding: p.Binding, Key: operationID, URL: origin + "/reviews/#token=" + token, Unsubscribe: origin + "/reviews/#unsubscribe=" + token}
	switch kind {
	case KindInvite, KindResend:
		m.Template, m.Subject, m.Message = TemplateInvitation, "How was your purchase?", "Share an honest review of the products you purchased. Photos and a short video are welcome."
	case KindReminder:
		m.Template, m.Subject, m.Message = TemplateReminder, "A quick reminder: how was your purchase?", "You still have products to review from your order. It only takes a minute."
	default:
		return Mail{}, fmt.Errorf("unknown invitation kind %q", kind)
	}
	return m, nil
}

// Reviewable: a product of the completed purchase still awaits its review.
func Reviewable(p Purchase) bool {
	if p.Status != "completed" {
		return false
	}
	for _, i := range p.Items {
		if i.Published && i.ReviewsAllowed && i.Quantity > 0 && i.Review == nil {
			return true
		}
	}
	return false
}
