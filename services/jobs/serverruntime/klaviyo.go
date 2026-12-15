package serverruntime

import (
	"context"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/url"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/jobs/internal/modules/klaviyo"
	"tabcommerce.io/jobs/internal/modules/notifications"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/sealedbox"
)

// KlaviyoCustomerHook records customer or visitor admissions using the same store
// identity and transaction as the native producer. Only Jobs schedules River work.
func KlaviyoCustomerHook(ctx context.Context, tx pgx.Tx, store uuid.UUID, raw []byte) error {
	return (&klaviyo.Service{StoreID: store}).EnqueueTx(ctx, tx, raw)
}

// SubscriptionConfirmationSender uses the shop's existing verified notification provider.
func SubscriptionConfirmationSender(db *pgxpool.Pool, key *sealedbox.PrivateKey, sender *email.Client) func(context.Context, uuid.UUID, string, string, string, string) error {
	return func(ctx context.Context, store uuid.UUID, to, origin, confirm, leave string) error {
		cfg, err := notifications.Provider(ctx, sqlc.New(db), key, store)
		if err != nil {
			return err
		}
		if !cfg.Configured() {
			return fmt.Errorf("notification provider unavailable")
		}
		site, err := url.Parse(origin)
		if err != nil {
			return err
		}
		// Marketing consent mail is not needed to complete anything: a bounce or a complaint stops it
		// (notifications.md "Bounces and complaints"). The request stays pending like any unconfirmed
		// one, and the shopper is told the same as anyone else, so the form does not reveal the list.
		if reason, err := domain.Suppressed(ctx, db, to, false); err != nil || reason != "" {
			return err
		}
		base := origin + "/subscriptions/#"
		tmpl, _ := domain.Default("subscription_confirmation")
		body, err := domain.Render(ctx, tmpl, map[string]any{"shop": map[string]string{"name": site.Host}, "confirm_url": base + "confirm=" + confirm, "unsubscribe_url": base + "unsubscribe=" + leave})
		if err != nil {
			return err
		}
		result, err := sender.Send(ctx, cfg, email.Message{Key: uuid.NewString(), From: cfg.From, To: []string{to}, Subject: body.Subject, HTML: body.HTML, ListUnsubscribe: base + "unsubscribe=" + leave})
		if err != nil {
			return err
		}
		if result.Status != "accepted" {
			return fmt.Errorf("confirmation mail unaccepted")
		}
		return nil
	}
}
