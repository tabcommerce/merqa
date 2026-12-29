package notifications

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/sealedbox"
)

// Provider reads only this store's verified revision.
func Provider(ctx context.Context, q *sqlc.Queries, key *sealedbox.PrivateKey, _ uuid.UUID) (email.Config, error) {
	if email.Managed() {
		cfg, err := (&email.Client{}).ManagedConfig(ctx)
		if !cfg.Configured() {
			if err == nil {
				err = email.ErrTemporary
			}
			return email.Config{}, err
		}
		row, err := q.ManagedSender(ctx)
		if err != nil {
			return email.Config{}, err
		}
		if _, _, _, err = cfg.ApplySender(row.Profile, row.Name, row.Contact); err != nil {
			return email.Config{}, err
		}
		return cfg, nil
	}
	row, err := q.GetNotificationSettings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return email.Config{}, nil
	}
	if err != nil {
		return email.Config{}, err
	}
	if row.Revision != row.VerifiedRevision {
		return email.Config{}, nil
	}
	if key == nil {
		return email.Config{}, errors.New("notification key unavailable")
	}
	raw, err := key.Open(row.SealedConfig)
	if err != nil {
		return email.Config{}, err
	}
	var cfg email.Config
	if json.Unmarshal(raw, &cfg) != nil || !cfg.Configured() || cfg.From == "" {
		return email.Config{}, errors.New("invalid verified notification configuration")
	}
	return cfg, nil
}

func (s *Service) Work(ctx context.Context, job *river.Job[domain.JobArgs]) error {
	q := sqlc.New(s.deps.DB)
	a := job.Args
	row, err := q.GetNotificationDelivery(ctx, sqlc.GetNotificationDeliveryParams{EventID: a.EventID, ExpectedIdentity: a.StoreID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	finish := func(expected, state, reason, id string) error {
		_, err := q.SetNativeNotificationState(ctx, sqlc.SetNativeNotificationStateParams{EventID: a.EventID, Expected: expected, State: state, Reason: reason, ProviderID: id})
		return err
	}
	if row.State == "sending" {
		return finish("sending", "unknown", "send_unconfirmed", "")
	}
	if row.State != "pending" {
		return nil
	}
	if row.Template == reconciliationTemplate {
		cfg, err := Provider(ctx, q, s.deps.Key, a.StoreID)
		if err != nil {
			return err
		}
		if cfg.Provider == "" {
			return q.FailNotificationWithoutProvider(ctx, a.EventID)
		}
		recipient, err := q.ReconciliationMailOwner(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return finish("pending", "failed", "missing_recipient", "")
		}
		if err != nil {
			return err
		}
		return s.deliver(ctx, job, q, cfg, recipient, "Payment reconciliation finding", "<p>A payment differs from the store ledger. Review payment reconciliation findings in your store admin.</p>", finish)
	}
	if !domain.OrderTemplate(row.Template) {
		return finish("pending", "skipped", "context_unavailable", "")
	}
	staff := domain.StaffOrderEmail(row.Template)
	var order sqlc.NativeNotificationOrderRow
	if row.Template == "customer_withdrawal" || row.Template == "merchant_withdrawal" {
		var receipt sqlc.WithdrawalMailContextRow
		receipt, err = q.WithdrawalMailContext(ctx, a.EventID)
		order = sqlc.NativeNotificationOrderRow(receipt)
	} else {
		order, err = q.NativeNotificationOrder(ctx, row.OrderID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return finish("pending", "skipped", "order_gone", "")
	}
	if err != nil {
		return err
	}
	text, err := q.ReadOrderEmailState(ctx, row.Template)
	if err != nil {
		return err
	}
	if !text.Enabled {
		return finish("pending", "skipped", "disabled", "")
	}
	cfg, err := Provider(ctx, q, s.deps.Key, a.StoreID)
	if err != nil {
		return err
	}
	if cfg.Provider == "" {
		return q.FailNotificationWithoutProvider(ctx, a.EventID)
	}
	var texts map[string]domain.EmailTemplate
	var vars map[string]any
	if json.Unmarshal(text.Texts, &texts) != nil || json.Unmarshal(order.Vars, &vars) != nil {
		return errors.New("invalid notification context")
	}
	live := domain.LiveOrderEmail(row.Template, text.Revision, text.Enabled, text.Subject, text.Html)
	locale := order.Locale
	if row.Template != "customer_withdrawal" && row.Template != "merchant_withdrawal" {
		if staff {
			locale = text.DefaultLocale
		}
		format := domain.FormatOrderVariables(vars, cmp.Or(order.Locale, locale, "en"))
		switch row.Template {
		case "customer_processing_order":
			delivery, e := q.DigitalDeliveryMail(ctx, row.OrderID)
			if e != nil && !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
			if e == nil {
				orderVars, _ := vars["order"].(map[string]any)
				shop, _ := vars["shop"].(map[string]any)
				origin, _ := shop["url"].(string)
				origin = receiptOrigin(origin, s.deps.AdminOrigin)
				if origin != "" && orderVars != nil {
					var files []map[string]any
					if err := json.Unmarshal(delivery.Files, &files); err != nil {
						return err
					}
					orderVars["downloads"] = files
					orderVars["download_url"] = origin + "/checkouts/thank-you?key=" + url.QueryEscape(delivery.Receipt)
					orderVars["digital_only"] = delivery.DigitalOnly
				}
			}
		case "customer_refunded_order":
			refund, err := q.NativeNotificationRefund(ctx, sqlc.NativeNotificationRefundParams{OrderID: row.OrderID, RefundID: row.RefundID})
			if errors.Is(err, pgx.ErrNoRows) {
				return finish("pending", "failed", "refund_unavailable", "")
			}
			if err != nil {
				return err
			}
			if orderVars, ok := vars["order"].(map[string]any); ok {
				orderVars["refunded_formatted"] = format.Amount(refund.Cumulative)
			}
			vars["refund"] = map[string]any{"amount_formatted": format.Amount(refund.Amount), "partial": refund.Partial}
		case "customer_fulfillment_created":
			raw, err := q.NativeNotificationShipment(ctx, sqlc.NativeNotificationShipmentParams{OrderID: row.OrderID, EventID: a.EventID})
			if errors.Is(err, pgx.ErrNoRows) {
				return finish("pending", "skipped", "shipment_unavailable", "")
			}
			if err != nil {
				return err
			}
			var shipment map[string]any
			if err := json.Unmarshal(raw, &shipment); err != nil {
				return err
			}
			vars["shipment"] = shipment
		}
	}
	tmpl, source := domain.ChooseOrderEmail(row.Template, locale, text.DefaultLocale, texts, live, domain.ShippedOrderEmails)
	// The goods read in the letter's language: the order's, or the store's when no letter is written in it.
	if source.Language != domain.BaseLanguage(locale) {
		locale = text.DefaultLocale
	}
	if err := domain.NameOrderItems(ctx, s.deps.DB, order.MarketID, locale, vars); err != nil {
		return err
	}
	rendered, err := domain.Render(ctx, tmpl, vars)
	if errors.Is(err, domain.ErrRenderWorker) {
		// Leave the delivery pending for River. No provider call has started.
		if job.JobRow != nil && job.Attempt >= job.MaxAttempts {
			return finish("pending", "failed", "render_error", "")
		}
		return err
	}
	if err != nil {
		return finish("pending", "failed", "render_error", "")
	}
	recipient := order.Email
	if staff {
		recipient = order.OwnerEmail
	}
	if !staff && row.OrderID > 0 && !row.Test && strings.HasPrefix(row.Template, "customer_") {
		envelope, err := json.Marshal(map[string]any{"template": row.Template, "subject": rendered.Subject, "to": []string{recipient}, "bcc": []string{}})
		if err != nil {
			return err
		}
		transition := finish
		finish = func(expected, state, reason, id string) error {
			if state == "accepted" {
				return q.AcceptCustomerOrderMail(ctx, sqlc.AcceptCustomerOrderMailParams{EventID: a.EventID, ProviderID: id, Envelope: envelope, Html: rendered.HTML})
			}
			return transition(expected, state, reason, id)
		}
	}
	return s.deliver(ctx, job, q, cfg, recipient, rendered.Subject, rendered.HTML, finish)
}

func (s *Service) deliver(ctx context.Context, job *river.Job[domain.JobArgs], q *sqlc.Queries, cfg email.Config, recipient, subject, html string, finish func(string, string, string, string) error) error {
	a := job.Args
	if recipient == "" {
		return finish("pending", "failed", "missing_recipient", "")
	}
	// Every template sent here completes a purchase or informs the store's team: only a permanent bounce
	// stops it (notifications.md "Bounces and complaints"). It fails visibly, so the merchant can remove
	// the address from the suppression list and send again.
	if reason, err := domain.Suppressed(ctx, s.deps.DB, recipient, true); err != nil {
		return err
	} else if reason != "" {
		return finish("pending", "failed", "recipient_suppressed", "")
	}
	n, err := q.StartNotificationDelivery(ctx, sqlc.StartNotificationDeliveryParams{EventID: a.EventID, Provider: cfg.Provider})
	if err != nil || n == 0 {
		return err
	}
	result, sendErr := s.deps.Sender.Send(ctx, cfg, email.Message{Transactional: true, Key: a.EventID.String(), From: cfg.From, To: []string{recipient}, Subject: subject, HTML: html})
	switch {
	case errors.Is(sendErr, email.ErrTemporary):
		if job.JobRow != nil && job.Attempt >= job.MaxAttempts {
			return finish("sending", "failed", "provider_unavailable", "")
		}
		if err := finish("sending", "pending", "provider_unavailable", ""); err != nil {
			return err
		}
		return email.ErrTemporary
	case errors.Is(sendErr, email.ErrSuppressed):
		return finish("sending", "failed", "recipient_suppressed", "")
	case errors.Is(sendErr, email.ErrConfiguration), result.Status == "failed":
		return finish("sending", "failed", "provider_rejected", "")
	case sendErr == nil && result.Status == "accepted":
		return finish("sending", "accepted", "", result.ID)
	default:
		return finish("sending", "unknown", "send_unconfirmed", "")
	}
}

// Only use a configured port when the primary storefront shares the Admin
// hostname. A custom domain must never send an order key to a different host.
func receiptOrigin(primary, configured string) string {
	u, err := url.Parse(configured)
	if err != nil || u.User != nil || u.Host == "" || !strings.EqualFold(primary, "https://"+u.Hostname()) {
		return primary
	}
	if u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "localhost" || strings.HasSuffix(u.Hostname(), ".localhost") || u.Hostname() == "127.0.0.1")) {
		return u.Scheme + "://" + u.Host
	}
	return primary
}
