package metaconversions

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/metagraph"
)

// A periodic River slot serves funnel work. Purchase jobs have their own queue
// and never wait for a funnel Graph response or a funnel worker reservation.
func (s *Service) SweepFunnel(ctx context.Context) error {
	q := sqlc.New(s.DB)
	if err := q.PruneFunnelReceipts(ctx); err != nil {
		return err
	}
	stores, err := q.DueFunnelStores(ctx)
	if err != nil {
		return err
	}
	var g errgroup.Group
	g.SetLimit(4)
	for _, store := range stores {
		g.Go(func() error { return s.DrainFunnel(ctx, store) })
	}
	return g.Wait()
}
func (s *Service) DrainFunnel(ctx context.Context, store uuid.UUID) error {
	q := sqlc.New(s.DB)
	if err := q.PruneStoreFunnel(ctx); err != nil {
		return err
	}
	setting, err := q.GetPurchaseSetting(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !setting.Enabled || setting.State == "needs_token" {
		return nil
	}
	lease := uuid.New()
	n, err := q.ClaimFunnel(ctx, lease)
	if err != nil || n == 0 {
		return err
	}
	token, err := s.Key.Open(setting.SealedToken)
	if err != nil {
		return err
	}
	rows, err := q.ReadFunnelForDispatch(ctx, sqlc.ReadFunnelForDispatchParams{Lease: lease, Revision: setting.Revision})
	if err != nil || len(rows) == 0 {
		return err
	}
	events := make([]json.RawMessage, len(rows))
	for i, raw := range rows {
		events[i] = raw
	}
	body := map[string]any{"data": events}
	if setting.TestEventCode != "" {
		body["test_event_code"] = setting.TestEventCode
	}
	var ack struct {
		Received int `json:"events_received"`
	}
	attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err = s.Graph.Dataset(attempt, setting.PixelID, string(token), body, &ack)
	sent := err == nil && ack.Received == len(events)
	switch {
	case errors.Is(err, metagraph.ErrReauth), errors.Is(err, metagraph.ErrDenied):
		return q.HoldPurchaseToken(ctx, setting.Revision)
	case sent, errors.Is(err, metagraph.ErrRejected):
		return q.FinishFunnel(ctx, sqlc.FinishFunnelParams{Lease: lease, Sent: sent})
	default:
		// Keep the delay and event IDs. An unsent page can now yield its place to a cart or checkout.
		return q.ReleaseFunnel(ctx, lease)
	}
}
