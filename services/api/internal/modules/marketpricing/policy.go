package marketpricing

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/markets"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// Policy is the full market save (market-inheritance.md "Editions"): every
// paid setting is accepted, market domains must be the store's own, and plan
// limits (billing.md "Market and language limits") are checked.
type Policy struct {
	db     *pgxpool.Pool
	limits markets.LimitCheck
}

var _ markets.Policy = (*Policy)(nil)

func NewPolicy(d markets.PolicyDeps) *Policy {
	return &Policy{db: d.DB, limits: d.Limits}
}

func (p *Policy) Read(ctx context.Context, store uuid.UUID, settings *markets.MarketSettings) error {
	if p.db == nil {
		settings.AvailableDomains = []string{}
		return nil
	}
	rows, err := sqlc.New(p.db).ListDomains(ctx)
	if err != nil {
		return err
	}
	settings.AvailableDomains = availableDomains(rows)
	claimed := map[string]bool{}
	for _, market := range settings.Markets {
		claimed[market.Domain] = true
	}
	stale := slices.ContainsFunc(rows, func(row sqlc.Domain) bool {
		return row.Kind == "custom" && !row.IsPrimary && row.ServesMarket != claimed[row.Host]
	})
	if !stale {
		return nil
	}
	// Reads may race saves. Repair older bookkeeping from the document under the writer lock.
	return pgx.BeginFunc(ctx, p.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockSetup(ctx); err != nil {
			return err
		}
		return q.ReconcileMarketDomainFlags(ctx)
	})
}

func (p *Policy) Check(ctx context.Context, store uuid.UUID, c markets.Change) error {
	if err := p.validateDomains(ctx, store, c.Proposed); err != nil {
		return err
	}
	return checkLimits(ctx, p.limits, store, c.Before.SourceLocale, c.Before.Markets, c.Proposed)
}

func (p *Policy) SaveDomains(ctx context.Context, tx pgx.Tx, saved []markets.Market) error {
	q := sqlc.New(tx)
	if err := q.LockSetup(ctx); err != nil {
		return err
	}
	rows, err := q.ListDomains(ctx)
	if err != nil {
		return err
	}
	if err := validateDomains(availableDomains(rows), saved); err != nil {
		return err
	}
	hosts := []string{}
	for _, m := range saved {
		if m.Domain != "" {
			hosts = append(hosts, m.Domain)
		}
	}
	return q.SetMarketDomains(ctx, hosts)
}
