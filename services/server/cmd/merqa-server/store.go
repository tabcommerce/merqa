package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/serverruntime"
	migrate "tabcommerce.io/db-migrator/serverruntime"
	"tabcommerce.io/jobs/storearchive"
	"tabcommerce.io/platform/config"
	"tabcommerce.io/platform/fence"
	"tabcommerce.io/platform/storeidentity"
	"tabcommerce.io/server/cmd/exitstatus"
)

type storeCommand func(context.Context, []string) error

func generateStoreKeys(_ context.Context, args []string) error {
	if len(args) != 0 {
		return storeidentity.ErrArgument
	}
	return storeKeys(os.Stdout)
}

func runStore(ctx context.Context, args []string) error {
	commands := map[string]storeCommand{"keys": generateStoreKeys, "init": configureStore, "rekey": rekeyStore, "domain": storeDomain, "release-lease": releaseLease}
	commands["check-sample"] = func(_ context.Context, args []string) error {
		if len(args) != 0 {
			return storeidentity.ErrArgument
		}
		return serverruntime.CheckSampleStore()
	}
	registerStoreArchive(commands)
	if len(args) == 0 || commands[args[0]] == nil {
		return fmt.Errorf("%w: expected a store command", storeidentity.ErrArgument)
	}
	if err := config.LoadDotEnv(); err != nil {
		return err
	}
	return commands[args[0]](ctx, args[1:])
}

// Maintenance uses the migration owner's connection. Runtime pools require an existing identity.
func maintenancePool(ctx context.Context) (*pgxpool.Pool, error) {
	dsn, err := config.Required("POSTGRES_DSN")
	if err != nil {
		return nil, err
	}
	return pgxpool.New(ctx, dsn)
}

func storeArgument(flags *flag.FlagSet, args []string, value *string) (uuid.UUID, error) {
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return uuid.Nil, storeidentity.ErrArgument
	}
	id, err := uuid.Parse(*value)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, storeidentity.ErrArgument
	}
	return id, nil
}

func initStore(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("store init", flag.ContinueOnError)
	raw := flags.String("id", "", "store UUID")
	name := flags.String("name", "", "store name")
	id, err := storeArgument(flags, args, raw)
	if err != nil {
		return err
	}
	pool, err := maintenancePool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	return storeidentity.Init(ctx, pool, id, *name)
}

func rekeyStore(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("store rekey", flag.ContinueOnError)
	raw := flags.String("new-id", "", "replacement store UUID")
	id, err := storeArgument(flags, args, raw)
	if err != nil {
		return err
	}
	pool, err := maintenancePool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	buckets, err := rekeyBuckets()
	if err != nil {
		return err
	}
	return moveStore(ctx, pool, id, buckets)
}

func switchStore(ctx context.Context, pool *pgxpool.Pool, old, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var current uuid.UUID
		if err := tx.QueryRow(ctx, "SELECT store_id FROM public.store_identity WHERE rekey_from=$1 AND rekey_to=$2 FOR UPDATE", old, id).Scan(&current); err != nil {
			return err
		}
		if current == id {
			return nil
		}
		if current != old {
			return storeidentity.ErrIdentity
		}
		return storearchive.ReplaceStoreIdentity(ctx, tx, old, id)
	})
}
func exitCode(err error) int {
	switch {
	case errors.Is(err, fence.ErrLost):
		return exitstatus.RuntimeLeaseLost
	case err == nil:
		return 0
	case errors.Is(err, storeidentity.ErrArgument):
		return 2
	case errors.Is(err, storeidentity.ErrIdentity):
		return 3
	default:
		if status := archiveStatus(err); status != 0 {
			return status
		}
		if status := serverruntime.StoreDomainStatus(err); status != 0 {
			return status
		}
		if status := leaseStatus(err); status != 0 {
			return status
		}
		if status := migrate.CheckDownStatus(err); status != 0 {
			return status
		}
		return 1
	}
}
