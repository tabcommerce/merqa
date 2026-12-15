package serverruntime

import (
	"context"
	"io"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/samplestore"
	"tabcommerce.io/api/internal/modules/stores/domaincmd"
	"tabcommerce.io/api/internal/modules/stores/initcmd"
)

// ApplyStoreSetup is the merqa-server store init entry after identity provisioning.
func ApplyStoreSetup(ctx context.Context, db *pgxpool.Pool, expected string, args []string, out io.Writer) error {
	return initcmd.Run(ctx, db, expected, args, out)
}

// ManageStoreDomain is the merqa-server store domain entry (custom-domains.md "Command").
func ManageStoreDomain(ctx context.Context, db *pgxpool.Pool, expected string, args []string, out io.Writer) error {
	return domaincmd.Run(ctx, db, expected, args, out)
}

// StoreDomainStatus is the exit status of a refused store domain command, 0 for any other error.
func StoreDomainStatus(err error) int { return domaincmd.Status(err) }

func CheckSampleStore() error { return samplestore.Check() }
