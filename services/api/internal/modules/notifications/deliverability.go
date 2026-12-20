package notifications

import (
	"context"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/sealedbox"
)

type ProviderReason string

const (
	Ready                ProviderReason = "ready"
	NoProvider           ProviderReason = "no_provider"
	ProviderUnverified   ProviderReason = "provider_unverified"
	ManagedPending       ProviderReason = "managed_pending"
	ProviderStateUnknown ProviderReason = "provider_state_unknown"
)

// Managed readiness requires a network read before starting a transaction.
func OrderEmailReadiness(ctx context.Context, q *sqlc.Queries, key *sealedbox.PrivateKey, store uuid.UUID) ProviderReason {
	st, err := readSettings(ctx, q, key, store)
	switch {
	case err != nil:
		return ProviderStateUnknown
	case st.cfg.Provider == "managed" && !st.verified:
		return ManagedPending
	case !st.cfg.Configured():
		return NoProvider
	case !st.verified:
		return ProviderUnverified
	default:
		return Ready
	}
}

// VerifiedProvider is the provider the store's own email goes out through: the saved one, once a test was
// accepted at its revision (notifications.md "Provider"). A store without one answers the empty Config.
func VerifiedProvider(ctx context.Context, q *sqlc.Queries, key *sealedbox.PrivateKey, store uuid.UUID) (email.Config, error) {
	st, err := readSettings(ctx, q, key, store)
	if err != nil || !st.verified || st.cfg.From == "" {
		return email.Config{}, err
	}
	return st.cfg, nil
}

type OrderEmailSummary struct {
	Deliverable     bool
	Reason          ProviderReason
	FailedLast7Days int64
	AwaitingRetry   int64
	LastDeliveredAt *time.Time
}

func (s *Service) OrderEmailDeliverability(ctx context.Context, store uuid.UUID) (OrderEmailSummary, error) {
	q := sqlc.New(s.deps.DB)
	reason := OrderEmailReadiness(ctx, q, s.deps.Key, store)
	row, err := q.OrderEmailOutcomes(ctx, domain.OrderTemplateKeys())
	if err != nil {
		return OrderEmailSummary{}, err
	}
	out := OrderEmailSummary{Deliverable: reason == Ready, Reason: reason, FailedLast7Days: row.FailedLast7Days, AwaitingRetry: row.AwaitingRetry}
	if row.LastDeliveredAt.Valid {
		at := row.LastDeliveredAt.Time.UTC()
		out.LastDeliveredAt = &at
	}
	return out, nil
}
