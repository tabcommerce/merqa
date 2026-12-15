package payments

import (
	"context"
	"time"
)

// StatementEntry contains only the financial facts needed for reconciliation.
type StatementEntry struct {
	ID               string
	Amount           int64
	Currency, Status string
	At               time.Time
}
type StatementReader interface {
	Statement(context.Context, time.Time, time.Time) ([]StatementEntry, error)
}
