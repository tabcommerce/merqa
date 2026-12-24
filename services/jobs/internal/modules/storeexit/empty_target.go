package storeexit

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
)

// A migrated target has migration journals and the engine's default
// settings rows. Every other table, including a table without an identity FK,
// must be empty. Lock before checking so a concurrent insert cannot slip in.
func targetTables(ctx context.Context, db *pgxpool.Pool) ([]string, error) {
	rows, err := exitrestore.New(db).ArchiveTargetTables(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(rows))
	for _, r := range rows {
		names = append(names, pgx.Identifier{r.SchemaName, r.TableName}.Sanitize())
	}
	return names, nil
}
func lockEmptyTarget(ctx context.Context, tx pgx.Tx, names []string, expected uuid.UUID) error {
	// The relation names come from pg_catalog and are quoted with pgx.Identifier.
	lock := "LOCK TABLE " + strings.Join(names, ",") + " IN SHARE ROW EXCLUSIVE MODE"
	if _, err := tx.Exec(ctx, lock); err != nil {
		return err
	}
	clauses := make([]string, len(names))
	for i, name := range names {
		clause := name
		if name == pgx.Identifier([]string{"public", "store_identity"}).Sanitize() {
			clause += " WHERE store_id<>$1 OR rekey_from IS NOT NULL"
		}
		if name == pgx.Identifier([]string{"commerce", "purchase_settings"}).Sanitize() {
			clause += " WHERE enrolling OR notices OR charging OR extensions OR quarantined"
		}
		// Both support policies are seeded by migrations. Restore updates them
		// in place, so a missing singleton is also an invalid target.
		if name == pgx.Identifier([]string{"commerce", "support_duty"}).Sanitize() {
			clauses[i] = "NOT EXISTS (SELECT FROM " + name + " WHERE singleton AND version=0 AND NOT paused)"
			continue
		}
		if name == pgx.Identifier([]string{"commerce", "support_capacity"}).Sanitize() {
			clauses[i] = "NOT EXISTS (SELECT FROM " + name + " WHERE singleton AND version=0 AND retention_days=90 AND retained_after='-infinity' AND daily_upload_bytes=536870912)"
			continue
		}
		clauses[i] = "EXISTS (SELECT FROM " + clause + ")"
	}
	check := "SELECT " + strings.Join(clauses, " OR ")
	var present bool
	if err := tx.QueryRow(ctx, check, expected).Scan(&present); err != nil {
		return err
	}
	if present {
		return ErrNonempty
	}
	return exitrestore.New(tx).DeleteTargetIdentity(ctx, expected)
}
