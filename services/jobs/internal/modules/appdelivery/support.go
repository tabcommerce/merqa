package appdelivery

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

// QueueSupportAlert accepts only the duty sweep's internal reasons. There is
// no untrusted event bus input and no historic alert replay on new opt-in.
func (s *Service) QueueSupportAlert(ctx context.Context, tx pgx.Tx, reason string) error {
	switch reason {
	case "overdue", "offline", "expiring", "expired":
	default:
		return errIdentity
	}
	q := sqlc.New(tx)
	id, err := q.SupportAlertStore(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	e := Event{ID: uuid.New(), StoreID: id, Type: "support.alert", Time: s.Now().UTC()}
	body, err := eventBody(e, struct {
		ID     int    `json:"id"`
		Reason string `json:"reason"`
	}{Reason: reason})
	if err != nil {
		return err
	}
	return s.queue(ctx, q, e, body, nil)
}
