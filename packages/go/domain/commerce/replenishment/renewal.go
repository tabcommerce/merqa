// Package replenishment defines the shared quote and order boundary for
// physical purchase contracts. Payment always happens after commit.
package replenishment

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/payments"
)

var (
	ErrStock       = errors.New("replenishment stock unavailable")
	ErrUnavailable = errors.New("replenishment unavailable")
)

// Quote is expressed in minor units in the contract market.
type Quote struct {
	Unit     int64  `json:"unit"`
	Shipping int64  `json:"shipping"`
	Tax      int64  `json:"tax"`
	Total    int64  `json:"total"`
	Currency string `json:"currency"`
}

type Result struct {
	Quote    Quote
	Order    int64
	Checkout uuid.UUID
	Intent   payments.CheckoutIntent
}

// Renewal requotes a locked contract. If place is true the caller must
// validate that quote and bind the order to the cycle in the same transaction.
type Renewal func(ctx context.Context, tx pgx.Tx, contract uuid.UUID, cycle int32, place bool) (Result, error)

// Resolve takes a civil minute encoded in UTC, never the actual instant. Walk
// offset intervals in chronological order to resolve folds and gaps without
// allowing a DST adjustment to shift the following cycle.
func Resolve(wall time.Time, zone *time.Location) time.Time {
	start := wall.Add(-24 * time.Hour)
	for {
		local := start.In(zone)
		_, offset := local.Zone()
		_, end := local.ZoneBounds()
		candidate := wall.Add(-time.Duration(offset) * time.Second)
		if candidate.Before(start) {
			return start.UTC()
		}
		if end.IsZero() || candidate.Before(end) {
			return candidate.UTC()
		}
		if !end.After(start) {
			// Some zone files end a synthetic rule interval at the last day of a leap year.
			start = start.Add(time.Minute)
		} else {
			start = end.UTC()
		}
	}
}
