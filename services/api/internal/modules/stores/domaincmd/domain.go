// Package domaincmd is `merqa-server store domain`: the storefront domains of a running shop.
package domaincmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/storeidentity"
)

// Exit statuses of a refused command (custom-domains.md "Command"); the store is unchanged.
const (
	StatusNotFound     = 7
	StatusPrimary      = 8
	StatusServesMarket = 9
)

// Status is the exit status of a refusal, 0 for any other error.
func Status(err error) int {
	switch {
	case errors.Is(err, stores.ErrDomainNotFound):
		return StatusNotFound
	case errors.Is(err, stores.ErrPrimaryDomain):
		return StatusPrimary
	case errors.Is(err, stores.ErrDomainServesMarket):
		return StatusServesMarket
	}
	return 0
}

type listed struct {
	Host         string `json:"host"`
	Kind         string `json:"kind"`
	Primary      bool   `json:"primary"`
	ServesMarket bool   `json:"serves_market"`
}

// Run applies one of list, add <host>, remove <host>, set-primary <host> and reset-primary, and
// writes one JSON line. Every command is idempotent: repeating it reports "changed": false.
func Run(ctx context.Context, db *pgxpool.Pool, expected string, args []string, w io.Writer) error {
	hosts := map[string]int{"list": 0, "reset-primary": 0, "add": 1, "remove": 1, "set-primary": 1}
	if len(args) == 0 || expected == "" {
		return storeidentity.ErrArgument
	}
	if want, ok := hosts[args[0]]; !ok || len(args)-1 != want || want == 1 && args[1] == "" {
		return storeidentity.ErrArgument
	}
	id, err := storeidentity.Load(ctx, db, expected)
	if err != nil {
		return err
	}
	service, actor := stores.New(stores.Deps{DB: db}), audit.Actor{StoreID: id}
	var change stores.DomainChange
	switch args[0] {
	case "list":
		domains, err := sqlc.New(db).ListDomains(ctx)
		if err != nil {
			return err
		}
		out := struct {
			Primary string   `json:"primary"`
			Domains []listed `json:"domains"`
		}{Domains: []listed{}}
		for _, d := range domains {
			if d.IsPrimary {
				out.Primary = d.Host
			}
			out.Domains = append(out.Domains, listed{d.Host, d.Kind, d.IsPrimary, d.ServesMarket})
		}
		return json.NewEncoder(w).Encode(out)
	case "add":
		change, err = service.AddDomain(ctx, actor, args[1])
	case "remove":
		change, err = service.RemoveDomain(ctx, actor, args[1])
	case "set-primary":
		change, err = service.SetPrimaryDomain(ctx, actor, args[1])
	case "reset-primary":
		change, err = service.SetPrimaryDomain(ctx, actor, "")
	}
	if errors.Is(err, stores.ErrDomainInput) || errors.Is(err, stores.ErrPlatformDomain) {
		return fmt.Errorf("%w: %v", storeidentity.ErrArgument, err)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(w).Encode(change)
}
