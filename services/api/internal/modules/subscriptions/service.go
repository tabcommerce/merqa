// Package subscriptions reads newsletter consent from the store customer record.
package subscriptions

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/adminerr"
)

// Subscription is one consent record: who, in which state, and when consent was asked for, confirmed or
// withdrawn (Unix seconds, 0 when it did not happen).
type Subscription struct {
	ID             int64  `json:"id"`
	Email          string `json:"email"`
	State          string `json:"state" enum:"pending,subscribed,unsubscribed"`
	ConsentedAt    int64  `json:"consented_at"`
	ConfirmedAt    int64  `json:"confirmed_at"`
	UnsubscribedAt int64  `json:"unsubscribed_at"`
}

type Service struct{ queries *sqlc.Queries }

func New(db sqlc.DBTX) *Service { return &Service{queries: sqlc.New(db)} }

// Get leaves the consent times at zero because the customer record has no consent timeline.
func (s *Service) Get(ctx context.Context, store uuid.UUID, id int64) (Subscription, error) {
	row, err := s.queries.NativeCustomerSubscription(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Subscription{}, &adminerr.Error{Status: 404, Code: "merqa_subscription_not_found", Message: "Subscription not found."}
	}
	if err != nil {
		return Subscription{}, err
	}
	state := "unsubscribed"
	if row.Subscribed {
		state = "subscribed"
	}
	return Subscription{ID: id, Email: row.Email, State: state}, nil
}
