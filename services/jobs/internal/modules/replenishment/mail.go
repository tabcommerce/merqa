package replenishment

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/notifications"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/email"
)

// Updates never includes internal reasons, staff notes, addresses, or a
// credential. The link requires the customer's ordinary account session.
func (w *Worker) Updates(ctx context.Context) error {
	for range 32 {
		err := w.update(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (w *Worker) update(ctx context.Context) error {
	q := sqlc.New(w.DB)
	r, err := q.LeasePurchaseUpdate(ctx)
	if err != nil {
		return err
	}
	if r.CurrentVersion == r.Version && notifications.SuppressionAddress(r.Recipient) != "" {
		reason, err := notifications.Suppressed(ctx, w.DB, r.Recipient, true)
		if err != nil {
			return err
		}
		if reason == "" {
			if _, err = w.Send(ctx, Notice{Key: r.ID, Host: r.Host, To: r.Recipient, Kind: r.Kind, Reason: r.Reason}); err != nil && !errors.Is(err, email.ErrUncertain) {
				return err
			}
		}
	}
	return q.FinishPurchaseUpdate(ctx, r.ID)
}

func amount(cents int64) string { return fmt.Sprintf("$%d.%02d", cents/100, cents%100) }
func (n Notice) Message(from string) (email.Message, error) {
	u, err := url.Parse("https://" + n.Host)
	if err != nil || u.Hostname() == "" || u.Host != n.Host || u.User != nil || strings.ContainsAny(n.Host, "/?#\\") {
		return email.Message{}, errors.New("invalid storefront domain")
	}
	u.Path = "/account"
	subject := "Your recurring delivery has changed"
	body := "Sign in to review your recurring delivery and any next steps."
	switch n.Kind {
	case "":
		subject = "Upcoming recurring delivery"
		q := n.Quote
		body = fmt.Sprintf("Your next automatic payment is scheduled for %s. Item: %s. Delivery area: %s. Quantity: %d. Unit price: %s. Shipping: %s. Tax: %s. Total: %s USD. You can review delivery details, skip, pause, or cancel in your account before payment.", n.Due.Format("2 Jan 2006 15:04 MST (-07:00)"), n.Item, n.Destination, n.Quantity, amount(q.Unit), amount(q.Shipping), amount(q.Tax), amount(q.Total))
	case "attention":
		subject = "Please review your recurring delivery"
		switch n.Reason {
		case "quote_changed", "cap_exceeded":
			body = "The price changed. Review the new amount in your account before scheduling another payment."
		case "shortage":
			body = "There is not enough stock for your full delivery. No automatic payment will be made for this delivery."
		case "stock_available":
			body = "Stock is available again. Sign in to choose a new date. We will not collect the missed payment automatically."
		case "payment_declined", "payment_cancelled", "card_unavailable":
			body = "Please check your payment method and order status before scheduling another delivery."
		case "authentication_required":
			body = "Your bank requires confirmation. Sign in to check the original payment."
		case "payment_delayed", "manual_review":
			body = "The payment result is still being checked. Do not pay again."
		case "missed_window", "charging_stopped":
			body = "This delivery was stopped before payment. Sign in to choose a future delivery date."
		}
	case "cancelled":
		subject = "Your recurring delivery was cancelled"
	case "paused":
		subject = "Your recurring delivery was paused"
	case "skipped":
		subject = "Your recurring delivery was skipped"
	case "activated":
		subject = "Your recurring delivery is active"
	case "renewed":
		subject = "Your recurring delivery payment was received"
	}
	return email.Message{Key: n.Key.String(), From: from, To: []string{n.To}, Subject: subject, HTML: "<p>" + html.EscapeString(body) + `</p><p><a href="` + html.EscapeString(u.String()) + `">Manage recurring deliveries</a></p>`}, nil
}
