// Package schemaversion checks the database contract of this server build.
package schemaversion

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Head is the newest migration included in the release.
const Head = 52

// Applied reads the version the migrator recorded, without taking its lock.
func Applied(ctx context.Context, db *pgxpool.Pool) (version int, dirty bool, err error) {
	err = db.QueryRow(ctx, "SELECT version, dirty FROM public.schema_migrations").Scan(&version, &dirty)
	return version, dirty, err
}

func Check(ctx context.Context, db *pgxpool.Pool) error {
	version, dirty, err := Applied(ctx, db)
	if err != nil {
		return fmt.Errorf("read schema version (initialize the database with migrate up): %w", err)
	}
	switch {
	case dirty || version > Head:
		return fmt.Errorf("database schema %d (dirty=%t), server expects %d: restore the pre-upgrade backup before starting the old image", version, dirty, Head)
	case version < Head:
		return fmt.Errorf("database schema %d, server expects %d: run migrate up before starting the server", version, Head)
	}
	return nil
}
