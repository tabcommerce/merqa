package notifications

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/email"
)

// CustomerCode accepts only an authenticated central Storefront letter for the store's own customers. No
// customer-code table, session credential or arbitrary template.
func (s *Service) CustomerCode(ctx context.Context, l domain.CustomerLetter) error {
	if l.Source != nativesource.ID(l.Store) {
		return nil
	}
	q := sqlc.New(s.deps.DB)
	shop, err := q.ClaimCustomerCodeDelivery(ctx, l.Delivery)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	st, err := s.config(ctx, l.Store)
	if err != nil {
		return err
	}
	finish := func(state, reason, id string) error {
		return q.FinishCustomerCodeDelivery(ctx, sqlc.FinishCustomerCodeDeliveryParams{State: state, Provider: st.cfg.Provider, ProviderID: id, Reason: reason, EventID: l.Delivery})
	}
	if !st.verified || st.cfg.From == "" {
		return finish("failed", "customer_code_no_provider", "")
	}
	lang, err := readLanguageState(ctx, q, l.Store, "customer_code")
	if err != nil {
		return err
	}
	if !lang.live.Enabled {
		return finish("skipped", "customer_code_disabled", "")
	}
	// A sign-in code completes the customer's own request; only a permanent bounce stops it
	// (notifications.md "Bounces and complaints").
	if reason, err := domain.Suppressed(ctx, s.deps.DB, l.Email, true); err != nil {
		return err
	} else if reason != "" {
		return finish("failed", "recipient_suppressed", "")
	}
	// Written in the language the shopper browses in: the merchant's text for it, else the built-in one, else
	// the store's default language (notifications.md "Order email languages").
	template, _ := domain.ChooseOrderEmail("customer_code", l.Locale, lang.defaultLang, lang.texts, lang.live, domain.ShippedOrderEmails)
	mail, err := domain.Render(ctx, template, map[string]any{"shop": map[string]any{"name": shop}, "code": l.Code})
	if err != nil {
		return finish("failed", "customer_code_render", "")
	}
	result, err := s.deps.Sender.Send(ctx, st.cfg, email.Message{Transactional: true, Key: "customer-code/" + l.Store.String() + "/" + l.Delivery.String(), From: st.cfg.From, To: []string{l.Email}, Subject: mail.Subject, HTML: mail.HTML})
	if err != nil || result.Status == "failed" {
		return finish("failed", "customer_code_not_accepted", "")
	}
	if result.Status != "accepted" {
		return finish("unknown", "customer_code_unconfirmed", "")
	}
	return finish("accepted", "", result.ID)
}
