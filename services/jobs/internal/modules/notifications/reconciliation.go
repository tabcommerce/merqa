package notifications

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

const reconciliationTemplate = "payment_reconciliation_finding"

// QueueReconciliationMail commits the claim, delivery and River job together.
func (s *Service) QueueReconciliationMail(ctx context.Context) (time.Time, error) {
	var found bool
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		_, err := q.ClaimReconciliationMail(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		store, err := q.ReviewExitIdentity(ctx)
		if err != nil {
			return err
		}
		event := uuid.New()
		if err = q.InsertNotificationDelivery(ctx, sqlc.InsertNotificationDeliveryParams{EventID: event, Template: reconciliationTemplate}); err != nil {
			return err
		}
		_, err = s.deps.Queue.InsertTx(ctx, tx, domain.JobArgs{StoreID: store, EventID: event}, &river.InsertOpts{Queue: "notifications", MaxAttempts: 25})
		return err
	})
	if found {
		return time.Now(), err
	}
	return time.Time{}, err
}
