package stores

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/storeidentity"
)

// Refusals of a domain change (custom-domains.md "Primary domain"). Each leaves the store as it was.
var (
	ErrDomainInput        = errors.New("domain_invalid: give one lowercase host name, without scheme, port or path")
	ErrDomainNotFound     = errors.New("domain_not_found: the store has no such domain")
	ErrPrimaryDomain      = errors.New("primary_domain: this is the store's primary domain; make another domain primary first")
	ErrDomainServesMarket = errors.New("domain_serves_market: a market is served on this domain; remove it from the market first")
	ErrPlatformDomain     = errors.New("platform_domain: the store's platform domain cannot be added or removed")
)

// DomainChange is the outcome of a domain command: the store's primary domain afterwards and
// whether the command changed anything.
type DomainChange struct {
	Primary string `json:"primary"`
	Changed bool   `json:"changed"`
}

func domainHost(raw string) (string, error) {
	host := strings.TrimSpace(raw)
	if !validSetupField("primary_domain", host) {
		return "", ErrDomainInput
	}
	return host, nil
}

// lockedDomains reads the store's domains under the store lock, after checking the identity.
func lockedDomains(ctx context.Context, q *sqlc.Queries, expected uuid.UUID) ([]sqlc.Domain, string, error) {
	if err := q.LockSetup(ctx); err != nil {
		return nil, "", err
	}
	id, err := q.InstanceID(ctx)
	if err != nil {
		return nil, "", err
	}
	if id != expected {
		return nil, "", storeidentity.ErrIdentity
	}
	rows, err := q.ListDomains(ctx)
	primary := ""
	for _, d := range rows {
		if d.IsPrimary {
			primary = d.Host
		}
	}
	return rows, primary, err
}

// A market written by an older release can reference a domain before its flag was set.
func requireUnusedDomain(ctx context.Context, q *sqlc.Queries, domain sqlc.Domain) error {
	if domain.ServesMarket {
		return ErrDomainServesMarket
	}
	used, err := q.MarketReferencesDomain(ctx, domain.Host)
	if err != nil {
		return err
	}
	if used {
		return ErrDomainServesMarket
	}
	return nil
}

// SetPrimaryDomain makes one of the store's domains its primary domain; an empty host names the
// platform domain. The other domains then redirect to it, and every link the store generates uses
// it. A domain a market is served on keeps serving that market and cannot become primary. Choosing
// the current primary changes nothing.
func (s *Service) SetPrimaryDomain(ctx context.Context, actor audit.Actor, host string) (DomainChange, error) {
	if host != "" {
		var err error
		if host, err = domainHost(host); err != nil {
			return DomainChange{}, err
		}
	}
	var out DomainChange
	err := s.inTx(ctx, func(q *sqlc.Queries) error {
		rows, primary, err := lockedDomains(ctx, q, actor.StoreID)
		if err != nil {
			return err
		}
		var target *sqlc.Domain
		for i, d := range rows {
			if d.Host == host || host == "" && d.Kind == "platform" {
				target = &rows[i]
			}
		}
		switch {
		case target == nil:
			return ErrDomainNotFound
		case target.IsPrimary:
			out = DomainChange{Primary: target.Host}
			return nil
		}
		if err := requireUnusedDomain(ctx, q, *target); err != nil {
			return err
		}
		if err := q.ClearSetupPrimary(ctx); err != nil {
			return err
		}
		if err := q.SelectSetupDomain(ctx, target.Host); err != nil {
			return err
		}
		out = DomainChange{Primary: target.Host, Changed: true}
		return auditDomain(ctx, q, actor, "store.primary_domain_changed", map[string]string{"from": primary, "to": target.Host})
	})
	return out, err
}

// AddDomain records a host name the storefront also answers on. The hosting environment routes it
// and holds its certificate; here it only becomes one of the store's domains. Adding it again
// changes nothing.
func (s *Service) AddDomain(ctx context.Context, actor audit.Actor, raw string) (DomainChange, error) {
	host, err := domainHost(raw)
	if err != nil {
		return DomainChange{}, err
	}
	var out DomainChange
	err = s.inTx(ctx, func(q *sqlc.Queries) error {
		rows, primary, err := lockedDomains(ctx, q, actor.StoreID)
		if err != nil {
			return err
		}
		out.Primary = primary
		for _, d := range rows {
			if d.Host == host && d.Kind == "platform" {
				return ErrPlatformDomain
			}
		}
		n, err := q.AddCustomDomain(ctx, host)
		if err != nil || n == 0 {
			return err
		}
		out.Changed = true
		return auditDomain(ctx, q, actor, "store.domain_added", map[string]string{"host": host})
	})
	return out, err
}

// RemoveDomain forgets a custom domain. The primary domain is refused: its links are in emails and
// feeds, so the owner first makes another domain primary. Removing an absent domain changes nothing.
func (s *Service) RemoveDomain(ctx context.Context, actor audit.Actor, raw string) (DomainChange, error) {
	host, err := domainHost(raw)
	if err != nil {
		return DomainChange{}, err
	}
	var out DomainChange
	err = s.inTx(ctx, func(q *sqlc.Queries) error {
		rows, primary, err := lockedDomains(ctx, q, actor.StoreID)
		if err != nil {
			return err
		}
		out.Primary = primary
		for _, d := range rows {
			switch {
			case d.Host != host:
			case d.Kind == "platform":
				return ErrPlatformDomain
			case d.IsPrimary:
				return ErrPrimaryDomain
			default:
				if err := requireUnusedDomain(ctx, q, d); err != nil {
					return err
				}
			}
		}
		n, err := q.RemoveCustomDomain(ctx, host)
		if err != nil || n == 0 {
			return err
		}
		out.Changed = true
		return auditDomain(ctx, q, actor, "store.domain_removed", map[string]string{"host": host})
	})
	return out, err
}

func auditDomain(ctx context.Context, q *sqlc.Queries, actor audit.Actor, action string, changes map[string]string) error {
	raw, err := json.Marshal(changes)
	if err != nil {
		return fmt.Errorf("audit %s: %w", action, err)
	}
	return q.InsertAuditEvent(ctx, sqlc.InsertAuditEventParams{UserID: pgtype.UUID{Bytes: actor.UserID, Valid: actor.UserID != uuid.Nil},
		Action: action, ResourceType: "store", ResourceID: actor.StoreID.String(), Changes: raw, Outcome: "succeeded"})
}
