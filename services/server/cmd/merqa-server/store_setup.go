package main

import (
	"context"
	"flag"
	"io"
	"os"

	"github.com/google/uuid"
	"tabcommerce.io/api/serverruntime"
	"tabcommerce.io/platform/storeidentity"
)

// configureStore handles both provisioning an identity in a migrated, empty
// database and applying settings to an already provisioned instance.
func configureStore(ctx context.Context, args []string) error {
	expected := os.Getenv("MERQA_STORE_ID")
	provision := flag.NewFlagSet("store init", flag.ContinueOnError)
	provision.SetOutput(io.Discard)
	id := provision.String("id", "", "new identity")
	provision.String("name", "", "store name")
	if err := provision.Parse(args); err == nil && *id != "" {
		if expected != "" {
			want, err := uuid.Parse(expected)
			if err != nil {
				return storeidentity.ErrArgument
			}
			requested, err := uuid.Parse(*id)
			if err != nil {
				return storeidentity.ErrArgument
			}
			if want != requested {
				return storeidentity.ErrIdentity
			}
		}
		return initStore(ctx, args)
	}
	if expected == "" {
		return storeidentity.ErrArgument
	}
	pool, err := maintenancePool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	return serverruntime.ApplyStoreSetup(ctx, pool, expected, args, os.Stdout)
}

// storeDomain lists and changes the storefront domains of a provisioned instance; it is safe while
// the store is serving.
func storeDomain(ctx context.Context, args []string) error {
	expected := os.Getenv("MERQA_STORE_ID")
	if expected == "" {
		return storeidentity.ErrArgument
	}
	pool, err := maintenancePool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	return serverruntime.ManageStoreDomain(ctx, pool, expected, args, os.Stdout)
}
