// Package storeidentity reads the instance identity before a service starts.
package storeidentity

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Startup maps ErrArgument to exit status 2 and ErrIdentity to exit status 3.
var ErrArgument = errors.New("invalid MERQA_STORE_ID")
var ErrIdentity = errors.New("store identity unavailable or mismatched")

// Load checks MERQA_STORE_ID when configured and returns the persisted identity.
func Load(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, expected string) (uuid.UUID, error) {
	var want uuid.UUID
	if expected != "" {
		var err error
		want, err = uuid.Parse(expected)
		if err != nil {
			return uuid.Nil, ErrArgument
		}
	}
	var id uuid.UUID
	err := db.QueryRow(ctx, "SELECT store_id FROM public.store_identity").Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, fmt.Errorf("%w: initialize the store first", ErrIdentity)
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("read store identity: %w", err)
	}
	if expected != "" && id != want {
		return uuid.Nil, fmt.Errorf("%w: expected %s, database contains %s", ErrIdentity, want, id)
	}
	return id, nil
}

// Init creates the identity and initial settings in an empty migrated store.
func Init(ctx context.Context, db *pgxpool.Pool, id uuid.UUID, name string) error {
	if name == "" {
		name = "Store"
	}
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO public.store_identity(store_id) VALUES ($1)", id); err != nil {
			return fmt.Errorf("initialize store identity: %w", err)
		}
		_, err := tx.Exec(ctx, "INSERT INTO public.stores(name) VALUES ($1)", name)
		return err
	})
}
