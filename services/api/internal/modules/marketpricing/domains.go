package marketpricing

import (
	"context"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/markets"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var ErrDomain = markets.ErrDomain

func availableDomains(rows []sqlc.Domain) []string {
	hosts := []string{}
	for _, row := range rows {
		if row.Kind == "custom" && !row.IsPrimary {
			hosts = append(hosts, row.Host)
		}
	}
	return hosts
}

func (p *Policy) validateDomains(ctx context.Context, store uuid.UUID, markets []Market) error {
	if p.db == nil {
		return validateDomains(nil, markets)
	}
	rows, err := sqlc.New(p.db).ListDomains(ctx)
	if err != nil {
		return err
	}
	return validateDomains(availableDomains(rows), markets)
}

func validateDomains(hosts []string, markets []Market) error {
	allowed := map[string]bool{}
	for _, host := range hosts {
		allowed[host] = true
	}
	used := map[string]bool{}
	for _, m := range markets {
		if m.Domain == "" || (m.Inheritance != nil && m.Inheritance.DomainLanguage == "inherit") {
			continue
		}
		if !allowed[m.Domain] {
			return ErrDomain
		}
		if used[m.Domain] {
			return ErrDomain
		}
		used[m.Domain] = true
	}
	return nil
}
