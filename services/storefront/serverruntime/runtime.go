package serverruntime

import (
	"context"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/svc"

	"tabcommerce.io/storefront/internal/bootstrap"
)

type Marketing = svc.Marketing

func NewApp(ctx context.Context, ugcHost string, marketing Marketing) (*bootstrap.App, error) {
	return bootstrap.NewApp(ctx, ugcHost, marketing)
}

// CustomDomain checks the current storefront routing table, including pauses.
// A failed lookup must never authorize issuance.
func CustomDomain(ctx context.Context, app *bootstrap.App, host string) bool {
	row, err := sqlc.New(app.ServiceContext.DB).GetDomain(ctx, sqlc.GetDomainParams{Host: host})
	return err == nil && row.Kind == "custom"
}
