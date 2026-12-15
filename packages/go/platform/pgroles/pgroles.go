// Package pgroles keeps the service login roles of a live database equal to the grant files of
// db/roles. The migrator, which connects as the owner, calls it after every migration, beside
// eventbus.Initialize and riverqueue.Migrate: grants and catalog maintenance are statements over
// role and index names, which SQLc cannot express.
package pgroles

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Grant pairs a grant file of db/roles (its name without .sql) with the login role it describes.
type Grant struct{ File, Role string }

var roleFileName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// CommerceSchema pairs a base namespace with its mirror namespace. Production
// uses public/commerce; a private schema (e.g. a migration test) owns its pair.
func CommerceSchema(base string) string {
	if base == "public" {
		return "commerce"
	}
	return base + "_commerce"
}

// BindScript renders the repository's psql grant files for both namespaces.
func BindScript(body, base, role string) string {
	commerce := pgx.Identifier{CommerceSchema(base)}.Sanitize()
	return strings.NewReplacer(`:"schema"`, pgx.Identifier{base}.Sanitize(), `:"role"`, pgx.Identifier{role}.Sanitize(),
		"commerce.", commerce+".", "ON SCHEMA commerce ", "ON SCHEMA "+commerce+" ").Replace(body)
}

// Parse reads DB_ROLES: "storefront=pw_storefront,api=pw_api,jobs=pw_jobs". Role names differ
// by environment (and a development database has none), so they are configuration, not code.
func Parse(spec string) ([]Grant, error) {
	var out []Grant
	seen := map[string]bool{}
	for _, pair := range strings.Split(spec, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		file, role, ok := strings.Cut(pair, "=")
		file, role = strings.TrimSpace(file), strings.TrimSpace(role)
		if !ok || !roleFileName.MatchString(file) || role == "" || strings.Contains(role, "=") {
			return nil, fmt.Errorf("DB_ROLES: %q is not <grant file>=<role>", pair)
		}
		if seen[file] {
			return nil, fmt.Errorf("DB_ROLES: %s is listed twice", file)
		}
		seen[file] = true
		out = append(out, Grant{file, role})
	}
	return out, nil
}

// Apply makes each role's privileges in the current schema exactly what its grant file says:
// everything the role holds on the schema's tables, views and sequences is revoked and the file is
// applied, in one transaction, so a running service sees the old grants or the new ones and a
// grant removed from a file is removed from the database. The migrator runs it after every
// migration: grant files name tables and columns, so a new table, column, trigger target or
// sequence is refused to the services until the files are applied again.
//
// A role must exist already (its password is the operator's to set) and must be a least-privilege
// role: no elevated attribute, no membership, no owned object. Granting a file to anything else
// would only look like least privilege.
func Apply(ctx context.Context, pool *pgxpool.Pool, dir string, grants []Grant) error {
	var schema string
	if err := pool.QueryRow(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		return err
	}
	for _, grant := range grants {
		path := filepath.Join(dir, grant.File+".sql")
		body, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("role %s: %w", grant.Role, err)
		}
		if err := leastPrivilege(ctx, pool, grant.Role); err != nil {
			return err
		}
		quotedSchema, quotedRole := pgx.Identifier{schema}.Sanitize(), pgx.Identifier{grant.Role}.Sanitize()
		commerce := pgx.Identifier{CommerceSchema(schema)}.Sanitize()
		script := BindScript(string(body), schema, grant.Role)
		err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			// Revoking a table privilege revokes the same privilege on each of its columns.
			if _, err := tx.Exec(ctx, "REVOKE ALL ON SCHEMA "+commerce+" FROM "+quotedRole+
				"; REVOKE ALL ON ALL TABLES IN SCHEMA "+quotedSchema+","+commerce+" FROM "+quotedRole+
				"; REVOKE ALL ON ALL SEQUENCES IN SCHEMA "+quotedSchema+","+commerce+" FROM "+quotedRole); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, script)
			return err
		})
		if err != nil {
			return fmt.Errorf("role %s: applying %s: %w", grant.Role, path, err)
		}
		fmt.Printf("role %s: grants of %s applied\n", grant.Role, filepath.Base(path))
	}
	return nil
}

func leastPrivilege(ctx context.Context, pool *pgxpool.Pool, role string) error {
	var elevated, member, owner bool
	err := pool.QueryRow(ctx, `
		SELECT r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls,
		       EXISTS (SELECT 1 FROM pg_auth_members m WHERE m.member = r.oid),
		       EXISTS (SELECT 1 FROM pg_class c WHERE c.relowner = r.oid)
		         OR EXISTS (SELECT 1 FROM pg_proc p WHERE p.proowner = r.oid)
		         OR EXISTS (SELECT 1 FROM pg_namespace n WHERE n.nspowner = r.oid)
		         OR EXISTS (SELECT 1 FROM pg_database d WHERE d.datdba = r.oid)
		FROM pg_roles r WHERE r.rolname = $1`, role).Scan(&elevated, &member, &owner)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("role %q does not exist: create it first (LOGIN, its own password, nothing else)", role)
	case err != nil:
		return err
	case elevated:
		return fmt.Errorf("role %q has an elevated attribute (SUPERUSER, CREATEDB, CREATEROLE, REPLICATION or BYPASSRLS): not granted", role)
	case member:
		return fmt.Errorf("role %q is a member of another role: not granted", role)
	case owner:
		return fmt.Errorf("role %q owns a table, function, schema or database: not granted", role)
	}
	return nil
}

// DropInterruptedReindexes drops the invalid <index>_ccnew indexes an interrupted REINDEX INDEX
// CONCURRENTLY leaves in the current schema. River's leader reindexes river_job daily; stopped in
// the middle, it leaves such an index, and the Jobs role (MAINTAIN, not the owner) can neither drop
// it nor reindex past it. The migrator is the owner and runs while a release has Jobs stopped.
// ponytail: skips everything while any REINDEX is active in the database, so a build in progress
// is never taken for a leftover; the next run drops what remains.
func DropInterruptedReindexes(ctx context.Context, pool *pgxpool.Pool) ([]string, error) {
	rows, err := pool.Query(ctx, `
		SELECT c.relname::text
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema() AND NOT i.indisvalid AND c.relname ~ '_ccnew[0-9]*$'
		  AND NOT EXISTS (SELECT 1 FROM pg_stat_activity a
		                  WHERE a.datname = current_database() AND a.state = 'active' AND a.pid <> pg_backend_pid() AND a.query ~* '^\s*REINDEX')
		ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		// CONCURRENTLY cannot run in a transaction; one statement per index.
		if _, err := pool.Exec(ctx, "DROP INDEX CONCURRENTLY IF EXISTS "+pgx.Identifier{name}.Sanitize()); err != nil {
			return nil, fmt.Errorf("dropping the interrupted reindex %s: %w", name, err)
		}
		fmt.Printf("dropped the interrupted reindex %s\n", name)
	}
	return names, nil
}
