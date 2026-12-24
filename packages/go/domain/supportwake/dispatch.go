package supportwake

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/domain/supportwake/internal/wakedb"
)

// Run claims one callback at a time so a slow receiver cannot consume
// another receiver's lease. No transaction spans an outbound request.
func (s *Service) Run(ctx context.Context) error {
	if s.key == nil {
		return ErrUnavailable
	}
	if err := s.q.Prune(ctx); err != nil {
		return err
	}
	for range 4 {
		lease := uuid.New()
		row, err := s.q.Claim(ctx, lease)
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		if err = s.dispatch(ctx, lease, row); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) dispatch(ctx context.Context, lease uuid.UUID, row wakedb.ClaimRow) error {
	dst := s.open(row.Target)
	// Recheck the issuer's current membership and any external app grant
	// even when the token has not yet reached its own expiry.
	grant, err := s.q.ActiveGrant(ctx, row.TokenID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && dst.URL != "" && !acceptsTarget(grant.Kind, grant.Metadata, dst.URL)) {
		return s.q.DropReceiver(ctx, wakedb.DropReceiverParams{ID: row.ID, LeaseID: lease})
	}
	if err != nil {
		return err
	}
	ready, err := s.q.Ready(ctx, wakedb.ReadyParams{ID: row.ID, LeaseID: lease})
	if err != nil {
		return err
	}
	complete := wakedb.CompleteParams{ID: row.ID, LeaseID: lease, Sent: ready.Bool}
	if !ready.Bool {
		return s.q.Complete(ctx, complete)
	}

	var status int
	if dst.Kind == row.Kind && subscriptionID(row.TokenID, dst.Kind, dst.URL) == row.ID {
		status = s.deliver(ctx, row.ID, dst, row.EventID.Bytes, row.EventAt.Time)
	}
	switch {
	case status == http.StatusGone:
		return s.q.DropReceiver(ctx, wakedb.DropReceiverParams{ID: row.ID, LeaseID: lease})
	case accepted(row.Kind, status), status == http.StatusRequestEntityTooLarge, row.Attempts >= 10:
		return s.q.Complete(ctx, complete)
	default:
		// A single signal covers all outstanding conversations. Keep the
		// original body across retried sends and bound the outage cost.
		seconds := min(5<<min(row.Attempts-1, 8), 900)
		if row.Kind == Grok {
			seconds = max(seconds, 20)
		}
		return s.q.Retry(ctx, wakedb.RetryParams{ID: row.ID, LeaseID: lease, DelaySeconds: int32(seconds)})
	}
}
