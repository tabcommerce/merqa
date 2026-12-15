package markets

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Policy is an edition's market rules (an edition seam: core is Basic, the EE
// registration replaces it with the full payload).
type Policy interface {
	// Read completes settings before Admin sees them (EE: the store's custom domains).
	Read(ctx context.Context, store uuid.UUID, settings *MarketSettings) error
	// Check refuses a save before the market rules check it and anything is written.
	Check(ctx context.Context, store uuid.UUID, change Change) error
	// ReconcileCatalogs runs first in the save transaction, before the runtime and market locks.
	ReconcileCatalogs(ctx context.Context, tx pgx.Tx, store uuid.UUID, before, after []Market) error
	// SaveDomains validates the final domains and records them in the market transaction.
	SaveDomains(ctx context.Context, tx pgx.Tx, markets []Market) error
}

// Change is a save under review: the stored settings, the request and the
// markets that would be written.
type Change struct {
	Before   MarketSettings
	Request  []MarketInput
	Proposed []Market
}

// LimitCheck answers nil when the store may hold want of a metric, else an
// HTTP error (402 limit_reached); nil allows everything (OSS, billing off).
type LimitCheck func(ctx context.Context, store uuid.UUID, key string, want int64) error

// PolicyDeps are the process resources an edition policy may use.
type PolicyDeps struct {
	DB     *pgxpool.Pool
	Limits LimitCheck
}

// ErrDomain refuses a market domain the store doesn't own or that another market already serves.
var ErrDomain = errors.New("Choose an active custom domain owned by this store; each domain can serve only one market")

// PaidFieldError refuses a core save that names paid market settings.
type PaidFieldError struct {
	Market string
	Fields []string
}

func (e *PaidFieldError) Error() string {
	return fmt.Sprintf("Market %s: %s can't be changed in this edition; it manages market names, countries and status.", e.Market, strings.Join(e.Fields, ", "))
}

// Basic is the core policy: name, countries, status and handle only. Stored
// paid settings are written back untouched by merge; markets it creates are
// shipping-only. The primary flag may be repeated but not changed.
type Basic struct{}

func (Basic) Read(context.Context, uuid.UUID, *MarketSettings) error { return nil }

func (Basic) ReconcileCatalogs(context.Context, pgx.Tx, uuid.UUID, []Market, []Market) error {
	return nil
}

func (Basic) SaveDomains(context.Context, pgx.Tx, []Market) error { return nil }

func (Basic) Check(_ context.Context, _ uuid.UUID, c Change) error {
	primary := map[string]bool{}
	for _, m := range c.Before.Markets {
		primary[m.ID] = m.Primary
	}
	for _, m := range c.Request {
		fields, err := m.paidFields()
		if err != nil {
			return err
		}
		if m.Primary != nil && *m.Primary != primary[m.ID] {
			fields = append([]string{"primary"}, fields...)
		}
		if len(fields) > 0 {
			return &PaidFieldError{Market: m.ID, Fields: fields}
		}
	}
	return nil
}
