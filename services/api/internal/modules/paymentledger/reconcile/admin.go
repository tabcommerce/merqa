package reconcile

import (
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"time"
)

// Wake, when set, tells the payment process about a queued run. Without it the
// run waits for that process's next start or safety probe.
type Admin struct {
	DB   *pgxpool.Pool
	Wake func(context.Context) error
}
type FindingSummary struct {
	Expected    json.RawMessage `json:"expected,omitempty"`
	Actual      json.RawMessage `json:"actual,omitempty"`
	ID          int64           `json:"id"`
	Provider    string          `json:"provider"`
	Mode        string          `json:"mode"`
	Merchant    string          `json:"merchant"`
	Transaction string          `json:"transaction"`
	Kind        string          `json:"kind"`
	Status      string          `json:"status"`
	OccurredAt  time.Time       `json:"occurred_at"`
}

func (a Admin) List(ctx context.Context, after int64) ([]FindingSummary, error) {
	rows, err := sqlc.New(a.DB).ListReconciliationFindings(ctx, after)
	out := make([]FindingSummary, len(rows))
	for i, r := range rows {
		out[i] = FindingSummary{ID: r.ID, Provider: r.Provider, Mode: r.Mode, Merchant: r.Merchant, Transaction: r.ProviderTxnID, Kind: r.Kind, Status: r.Status, OccurredAt: r.OccurredAt, Expected: r.Expected, Actual: r.Actual}
	}
	return out, err
}
func (a Admin) Request(ctx context.Context) error {
	if err := sqlc.New(a.DB).RequestReconciliation(ctx); err != nil {
		return err
	}
	if a.Wake != nil {
		// The run is queued either way; an unreachable payment process picks it up on start.
		wake, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = a.Wake(wake)
	}
	return nil
}
func (a Admin) Acknowledge(ctx context.Context, id int64) (bool, error) {
	n, err := sqlc.New(a.DB).AcknowledgeReconciliation(ctx, id)
	return n == 1, err
}
