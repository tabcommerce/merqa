// Package roletest checks a least-privilege database role file (db/roles/*.sql) against the
// queries a service runs, the triggers its writes fire and the tables it must never reach.
//
// A Probe applies the file to a NOLOGIN role created inside one transaction (roles are
// cluster-wide but transactional: the rollback leaves nothing behind) and runs statements as
// that role. Committed gives a pool whose sessions run as a committed role, for libraries
// (River, Watermill) that open their own transactions.
package roletest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/platform/pgroles"
)

// Query is one query sqlc generated.
type Query struct{ Name, SQL string }

var generated = regexp.MustCompile("const \\w+ = `-- name: (\\w+) :\\w+\\n([^`]*)`")
var lineComment = regexp.MustCompile(`--[^\n]*`)

// Queries reads the SQL in generated sqlc files matching the patterns (relative to the test's
// package directory). A pattern that matches nothing fails the test.
func Queries(t testing.TB, patterns ...string) []Query {
	t.Helper()
	var out []Query
	for _, pattern := range patterns {
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) == 0 {
			t.Fatalf("no generated queries at %s (%v)", pattern, err)
		}
		for _, file := range files {
			body, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range generated.FindAllStringSubmatch(string(body), -1) {
				out = append(out, Query{Name: m[1], SQL: lineComment.ReplaceAllString(m[2], "")})
			}
		}
	}
	return out
}

// Without returns the queries not named in skip. Every name in skip must exist, so an exclusion
// cannot outlive its query.
func Without(t testing.TB, queries []Query, skip map[string]string) []Query {
	t.Helper()
	seen := map[string]bool{}
	var out []Query
	for _, q := range queries {
		if _, ok := skip[q.Name]; ok {
			seen[q.Name] = true
			continue
		}
		out = append(out, q)
	}
	for name := range skip {
		if !seen[name] {
			t.Errorf("excluded query %s no longer exists; remove it from the exclusions", name)
		}
	}
	return out
}

// tableRef captures the word after a keyword that can name a table, and the character after it: a
// name followed by "." or "(" is a qualifier or a function (IS DISTINCT FROM a.x, FROM unnest(...)).
var tableRef = regexp.MustCompile(`(?i)\b(for\s+|do\s+|key\s+)?(?:from|join|into|update)\s+((?:(?:public|commerce)\.)?[a-z_][a-z0-9_]*)\s*(.?)`)
var stringLiteral = regexp.MustCompile(`'(?:[^']|'')*'`)

// Words that follow those keywords without naming a table.
var notTables = map[string]bool{"set": true, "skip": true, "lateral": true, "unnest": true, "jsonb_array_elements": true, "jsonb_array_elements_text": true, "jsonb_each": true, "jsonb_each_text": true, "jsonb_object_keys": true, "jsonb_to_recordset": true, "generate_series": true, "regexp_split_to_table": true, "only": true, "of": true, "nowait": true}

// GrantsEveryQueriedTable is the static half of the check: every table a query names (or extra
// names, for library tables) appears in the role file. It needs no database.
func GrantsEveryQueriedTable(t testing.TB, roleFile string, queries []Query, extra map[string][]string) {
	t.Helper()
	grants, err := os.ReadFile(roleFile)
	if err != nil {
		t.Fatal(err)
	}
	granted := map[string]bool{}
	for _, m := range regexp.MustCompile(`:"schema"\.([a-z_][a-z0-9_]*)`).FindAllStringSubmatch(string(grants), -1) {
		granted[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`\bcommerce\.[a-z_][a-z0-9_]*`).FindAllString(lineComment.ReplaceAllString(string(grants), ""), -1) {
		granted[m] = true
	}
	used := map[string][]string{}
	for table, by := range extra {
		used[table] = append(used[table], by...)
	}
	for _, q := range queries {
		ctes := cteNames(q.SQL)
		for _, m := range tableRef.FindAllStringSubmatch(stringLiteral.ReplaceAllString(q.SQL, "''"), -1) {
			// FOR UPDATE, DO UPDATE and FOR KEY SHARE lock or upsert; they name no new table.
			if name := strings.TrimPrefix(strings.ToLower(m[2]), "public."); m[1] == "" && m[3] != "." && (m[3] != "(" || strings.HasPrefix(name, "commerce.")) && !notTables[name] && !ctes[name] {
				used[name] = append(used[name], q.Name)
			}
		}
	}
	var missing []string
	for table, by := range used {
		if !granted[table] {
			missing = append(missing, fmt.Sprintf("%s (used by %s)", table, strings.Join(dedupe(by), ", ")))
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("%s grants nothing on: %s", filepath.Base(roleFile), strings.Join(missing, "; "))
	}
}

var cte = regexp.MustCompile(`(?i)(?:\bwith|,)\s*(?:recursive\s+)?([a-z_][a-z0-9_]*)\s*(?:\([^)]*\)\s*)?as\s*(?:not\s+)?(?:materialized\s*)?\(`)

func cteNames(sql string) map[string]bool {
	names := map[string]bool{}
	for _, m := range cte.FindAllStringSubmatch(sql, -1) {
		names[strings.ToLower(m[1])] = true
	}
	return names
}

func dedupe(in []string) []string {
	sort.Strings(in)
	out := in[:0]
	for i, s := range in {
		if i == 0 || s != in[i-1] {
			out = append(out, s)
		}
	}
	return out
}

// Script reads a role file and binds its psql variables.
func Script(t testing.TB, roleFile, schema, role string) string {
	t.Helper()
	grants, err := os.ReadFile(roleFile)
	if err != nil {
		t.Fatal(err)
	}
	return pgroles.BindScript(string(grants), schema, role)
}

// InsufficientPrivilege reports SQLSTATE 42501, the only refusal the negative checks accept.
func InsufficientPrivilege(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42501"
}

// GRANT and DROP OWNED rewrite the same catalog ACL tuples even for distinct
// roles. BindScript targets a base schema and its paired commerce schema, so
// the base schema OID identifies their writers across test processes.
const aclLockClass = 0x70676131

// A test may hold a lock while it runs a process for many seconds, so only a wait far beyond that is a cycle.
var lockWait = "90s"

// A timeout aborts the statement's transaction. Use a savepoint so we can
// identify holders on this same connection even when the pool is exhausted.
func roleLock(ctx context.Context, tx pgx.Tx, name string, class, key int32, shared bool) error {
	var previous string
	if err := tx.QueryRow(ctx, `SELECT current_setting('lock_timeout'), set_config('application_name', $1, true)`, name).Scan(&previous, nil); err != nil {
		return err
	}
	err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
		if _, err := sp.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`, lockWait); err != nil {
			return err
		}
		query := `SELECT pg_advisory_xact_lock($1, $2)`
		if shared {
			query = `SELECT pg_advisory_xact_lock_shared($1, $2)`
		}
		if _, err := sp.Exec(ctx, query, class, key); err != nil {
			return err
		}
		_, err := sp.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`, previous)
		return err
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		return err
	}
	var holders string
	if e := tx.QueryRow(ctx, `
		SELECT coalesce(string_agg(format('%s (pid %s, %s)', a.application_name, l.pid, l.mode), ', '), 'already released')
		FROM pg_locks l JOIN pg_stat_activity a USING (pid)
		WHERE l.locktype='advisory' AND l.granted AND a.datname=current_database()
		  AND l.classid::int=$1 AND l.objid::int=$2 AND l.objsubid=2`, class, key).Scan(&holders); e != nil {
		return fmt.Errorf("looking up role lock holders: %v: %w", e, err)
	}
	return fmt.Errorf("role lock (%d, %d) held by %s: %w", class, key, holders, err)
}

// Privileges on the shared schema's tables live in catalog rows that the tests of every package
// write. A GRANT that commits while a Probe grants on the same table fails the Probe with "tuple
// concurrently updated", and a process that inspects the whole database's privileges must not
// start while another test's grants come and go. Probes share this advisory lock for their
// transaction, because they never commit; a test that commits grants on the shared schema holds
// it alone. Tests must not grant to PUBLIC: no lock hides that from another login.
// Always take it before the schema lock, which serializes ACL writers of one schema.
const grantLockClass, grantLockShared = 0x6d71, 1

// ExclusiveGrants holds the lock alone until the test ends: no Probe is open on db's database
// while the test runs. Call it first in a test that commits grants on the shared schema's tables
// for longer than one statement, or that starts a process checking its role's privileges.
func ExclusiveGrants(t testing.TB, db *pgxpool.Pool) {
	t.Helper()
	// The test continues to use the owner pool while it holds this lock.
	// Give the lock its own connection outside that pool.
	ctx := t.Context()
	conn, err := pgx.ConnectConfig(ctx, db.Config().ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tx.Rollback(context.Background()); err != nil {
			t.Errorf("releasing exclusive role lock: %v", err)
		}
	})
	if err := roleLock(ctx, tx, t.Name(), grantLockClass, grantLockShared, false); err != nil {
		t.Fatalf("waiting for other tests' role probes to end: %v", err)
	}
}

// Probe runs statements as the role inside one transaction that is rolled back at test end.
type Probe struct {
	t            testing.TB
	ctx          context.Context
	tx           pgx.Tx
	Role, Schema string
	file         string
}

// Begin creates a NOLOGIN role in a transaction on db, applies roleFile to it for db's current
// schema and switches the transaction to the role.
func Begin(t testing.TB, db *pgxpool.Pool, roleFile, prefix string) *Probe {
	t.Helper()
	ctx := context.Background()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tx.Rollback(ctx); err != nil {
			t.Errorf("rolling back role probe: %v", err)
		}
	})
	if err := roleLock(ctx, tx, t.Name(), grantLockClass, grantLockShared, true); err != nil {
		t.Fatal(err)
	}
	p := &Probe{t: t, ctx: ctx, tx: tx, Role: prefix + strings.ReplaceAll(uuid.NewString(), "-", "")[:12], file: filepath.Base(roleFile)}
	var oid int32
	if err := tx.QueryRow(ctx, `SELECT nspname, oid::int FROM pg_namespace WHERE nspname = current_schema()`).Scan(&p.Schema, &oid); err != nil {
		t.Fatal(err)
	}
	// The probe's uncommitted ACL edits live until rollback, just like its role.
	if err := roleLock(ctx, tx, t.Name(), aclLockClass, oid, false); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "CREATE ROLE "+pgx.Identifier{p.Role}.Sanitize()+" NOLOGIN; "+Script(t, roleFile, p.Schema, p.Role)); err != nil {
		t.Fatalf("applying %s: %v", p.file, err)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+pgx.Identifier{p.Role}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	return p
}

// Run executes sql as the role in a savepoint that is rolled back, and returns its error.
func (p *Probe) Run(sql string, args ...any) error {
	p.t.Helper()
	if _, err := p.tx.Exec(p.ctx, "SAVEPOINT probe"); err != nil {
		p.t.Fatal(err)
	}
	_, err := p.tx.Exec(p.ctx, sql, args...)
	if _, rollback := p.tx.Exec(p.ctx, "ROLLBACK TO SAVEPOINT probe"); rollback != nil {
		p.t.Fatal(rollback)
	}
	return err
}

// Keep executes sql as the role and keeps its effects for later statements of the probe; a
// failure is rolled back to before it, so the probe stays usable.
func (p *Probe) Keep(sql string, args ...any) error {
	p.t.Helper()
	return p.kept(func() error { _, err := p.tx.Exec(p.ctx, sql, args...); return err })
}

func (p *Probe) kept(run func() error) error {
	if _, err := p.tx.Exec(p.ctx, "SAVEPOINT keep"); err != nil {
		p.t.Fatal(err)
	}
	err := run()
	end := "RELEASE SAVEPOINT keep"
	if err != nil {
		end = "ROLLBACK TO SAVEPOINT keep"
	}
	if _, e := p.tx.Exec(p.ctx, end); e != nil {
		p.t.Fatal(e)
	}
	return err
}

// Owner executes sql as the session's owner (for fixtures the role may not write), keeps its
// effects and switches back to the role.
func (p *Probe) Owner(sql string, args ...any) {
	p.t.Helper()
	if _, err := p.tx.Exec(p.ctx, "RESET ROLE"); err != nil {
		p.t.Fatal(err)
	}
	_, err := p.tx.Exec(p.ctx, sql, args...)
	if err != nil {
		p.t.Fatalf("fixture %s: %v", sql, err)
	}
	if _, err := p.tx.Exec(p.ctx, "SET LOCAL ROLE "+pgx.Identifier{p.Role}.Sanitize()); err != nil {
		p.t.Fatal(err)
	}
}

// QueryRow runs a statement as the role and keeps its effects, like Keep, once Scan is called.
func (p *Probe) QueryRow(sql string, args ...any) pgx.Row { return keptRow{p, sql, args} }

type keptRow struct {
	p    *Probe
	sql  string
	args []any
}

func (r keptRow) Scan(dest ...any) error {
	return r.p.kept(func() error { return r.p.tx.QueryRow(r.p.ctx, r.sql, r.args...).Scan(dest...) })
}

var param = regexp.MustCompile(`\$(\d+)`)

// RunsEveryQuery prepares each query as the role and explains it with NULL arguments: EXPLAIN
// checks table and column privileges exactly as execution does, without running the query.
// Utility statements (LISTEN and LOCK TABLE) cannot be prepared and are run as they are.
func (p *Probe) RunsEveryQuery(queries []Query) {
	p.t.Helper()
	for i, q := range queries {
		sql := strings.TrimSpace(q.SQL)
		upper := strings.ToUpper(sql)
		if strings.HasPrefix(upper, "LISTEN ") || strings.HasPrefix(upper, "LOCK TABLE ") {
			if err := p.Run(sql); err != nil {
				p.t.Errorf("%s as the %s role: %v", q.Name, p.file, err)
			}
			continue
		}
		count := 0
		for _, m := range param.FindAllStringSubmatch(sql, -1) {
			n, _ := strconv.Atoi(m[1])
			count = max(count, n)
		}
		args := ""
		if count > 0 {
			args = "(" + strings.TrimSuffix(strings.Repeat("NULL,", count), ",") + ")"
		}
		name := fmt.Sprintf("probe_%d", i)
		if err := p.Run(fmt.Sprintf("PREPARE %s AS %s; EXPLAIN EXECUTE %s%s", name, sql, name, args)); err != nil {
			p.t.Errorf("%s as the %s role: %v", q.Name, p.file, err)
		}
	}
}

// Refuses requires every statement to fail with insufficient_privilege.
func (p *Probe) Refuses(statements ...string) {
	p.t.Helper()
	for _, sql := range statements {
		if err := p.Run(sql); !InsufficientPrivilege(err) {
			p.t.Errorf("%s: %v, want permission denied", sql, err)
		}
	}
}

// ClassifiesEveryTable requires every table and view of the schema to be either granted to the
// role (some privilege on it or a column of it) or named in refused, and every refused table to
// be wholly refused. A new table therefore fails until its role file or its refusal list decides.
func (p *Probe) ClassifiesEveryTable(refused map[string]string) {
	p.t.Helper()
	p.classifiesSchema(p.Schema, refused)
}

// ClassifiesCommerceTables makes every new commerce relation require an
// explicit decision for the role, independently of identically named public tables.
func (p *Probe) ClassifiesCommerceTables(refused map[string]string) {
	p.t.Helper()
	p.classifiesSchema(pgroles.CommerceSchema(p.Schema), refused)
}

func (p *Probe) classifiesSchema(schema string, refused map[string]string) {
	p.t.Helper()
	// Partitions are accessed through their parent. Check child ACLs too,
	// including column grants, so direct access cannot bypass that boundary.
	rows, err := p.tx.Query(p.ctx, `SELECT c.relname, c.relispartition,
 has_table_privilege($2, c.oid, 'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER,MAINTAIN')
 OR has_any_column_privilege($2, c.oid, 'SELECT,INSERT,UPDATE,REFERENCES')
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relkind IN ('r','p','v','m','f') ORDER BY 1`, schema, p.Role)
	if err != nil {
		p.t.Fatal(err)
	}
	seen := map[string]bool{}
	for rows.Next() {
		var name string
		var partition, granted bool
		if err := rows.Scan(&name, &partition, &granted); err != nil {
			p.t.Fatal(err)
		}
		seen[name] = true
		_, isRefused := refused[name]
		switch {
		case partition && granted:
			p.t.Errorf("%s grants direct access to partition %s; grant on the partitioned parent", p.file, name)
		case granted && isRefused:
			p.t.Errorf("%s: %s grants something on %s, which the test lists as refused", name, p.file, name)
		case !granted && !isRefused && !partition:
			p.t.Errorf("table %s is neither granted in %s nor listed as refused in the role test: decide which", name, p.file)
		}
	}
	if err := rows.Err(); err != nil {
		p.t.Fatal(err)
	}
	for name := range refused {
		if !seen[name] {
			p.t.Errorf("refused table %s does not exist; remove it from the list", name)
		}
	}
}

// Trigger event bits of pg_trigger.tgtype.
const (
	tgInsert = 1 << 2
	tgDelete = 1 << 3
	tgUpdate = 1 << 4
)

var (
	bodyComment = regexp.MustCompile(`--[^\n]*`)
	// EXECUTE in a PL/pgSQL body is dynamic SQL (EXECUTE FUNCTION belongs to CREATE TRIGGER, not to a body).
	bodyDynamic = regexp.MustCompile(`(?i)\bEXECUTE\b`)
	stmtInsert  = regexp.MustCompile(`(?i)\binsert\s+into\s+([a-z_][a-z0-9_]*)`)
	stmtUpdate  = regexp.MustCompile(`(?i)\bupdate\s+([a-z_][a-z0-9_]*)\s+set\b`)
	stmtDelete  = regexp.MustCompile(`(?i)\bdelete\s+from\s+([a-z_][a-z0-9_]*)`)
	stmtRead    = regexp.MustCompile(`(?i)\b(?:from|join)\s+([a-z_][a-z0-9_]*)`)
	stmtLocked  = regexp.MustCompile(`(?i)\bfrom\s+([a-z_][a-z0-9_]*)[^;]*\bfor\s+(?:share|update|no\s+key\s+update|key\s+share)\b`)
	stmtUpsert  = regexp.MustCompile(`(?i)\bon\s+conflict\b[^;]*\bdo\s+update\b`)
	stmtNextval = regexp.MustCompile(`(?i)\bnextval\(\s*'([a-z_][a-z0-9_]*)'`)
)

// need is one privilege a trigger body requires: on a table (SELECT, INSERT, UPDATE, DELETE,
// checked as "any column" for the first three) or a sequence (USAGE).
type need struct{ object, privilege string }

// triggerNeeds reads a PL/pgSQL body statement by statement.
//
// ponytail: lexical, like the query check above; it reads the statement shapes the schema's
// trigger functions use (INSERT ... ON CONFLICT DO UPDATE, UPDATE ... SET, DELETE FROM, FROM/JOIN,
// SELECT ... FOR SHARE, nextval('seq')) and checks "any column" for column privileges. It cannot
// read dynamic SQL, so CoversTriggers fails on a body that has EXECUTE instead of passing it
// unread. Upgrade path: run each trigger under the role on fixture rows.
func triggerNeeds(body string) []need {
	var out []need
	for _, stmt := range strings.Split(bodyComment.ReplaceAllString(body, ""), ";") {
		for _, m := range stmtInsert.FindAllStringSubmatch(stmt, -1) {
			out = append(out, need{m[1], "INSERT"})
			if stmtUpsert.MatchString(stmt) {
				out = append(out, need{m[1], "UPDATE"}, need{m[1], "SELECT"})
			}
		}
		for _, m := range stmtUpdate.FindAllStringSubmatch(stmt, -1) {
			out = append(out, need{m[1], "UPDATE"}, need{m[1], "SELECT"})
		}
		for _, m := range stmtDelete.FindAllStringSubmatch(stmt, -1) {
			out = append(out, need{m[1], "DELETE"}, need{m[1], "SELECT"})
		}
		for _, m := range stmtRead.FindAllStringSubmatch(stmt, -1) {
			out = append(out, need{m[1], "SELECT"})
		}
		for _, m := range stmtLocked.FindAllStringSubmatch(stmt, -1) {
			out = append(out, need{m[1], "UPDATE"})
		}
		for _, m := range stmtNextval.FindAllStringSubmatch(stmt, -1) {
			out = append(out, need{m[1], "USAGE"})
		}
	}
	return out
}

// CoversTriggers requires, for every trigger of the schema that the role's writes fire, the
// privileges its function body needs. Trigger functions run with the rights of the role whose
// statement fired them unless they are SECURITY DEFINER, so a role that may insert into domains
// must also be able to do what edge_domain_changed does. EXPLAIN does not fire triggers, so
// RunsEveryQuery cannot see these.
func (p *Probe) CoversTriggers() {
	p.t.Helper()
	rows, err := p.tx.Query(p.ctx, `SELECT c.relname, t.tgname, t.tgtype::int, p.prosrc, p.prosecdef,
 COALESCE(t.tgnewtable::text, ''), COALESCE(t.tgoldtable::text, ''),
 has_any_column_privilege($2, c.oid, 'INSERT'), has_any_column_privilege($2, c.oid, 'UPDATE'), has_table_privilege($2, c.oid, 'DELETE')
FROM pg_catalog.pg_trigger t
JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_proc p ON p.oid = t.tgfoid
WHERE n.nspname = $1 AND NOT t.tgisinternal ORDER BY 1, 2`, p.Schema, p.Role)
	if err != nil {
		p.t.Fatal(err)
	}
	type trigger struct {
		table, name, body, newTable, oldTable string
		events                                int
		definer, insert, update, delete       bool
	}
	var triggers []trigger
	for rows.Next() {
		var tr trigger
		if err := rows.Scan(&tr.table, &tr.name, &tr.events, &tr.body, &tr.definer, &tr.newTable, &tr.oldTable, &tr.insert, &tr.update, &tr.delete); err != nil {
			p.t.Fatal(err)
		}
		triggers = append(triggers, tr)
	}
	if err := rows.Err(); err != nil {
		p.t.Fatal(err)
	}
	for _, tr := range triggers {
		var fired []string
		if tr.events&tgInsert != 0 && tr.insert {
			fired = append(fired, "INSERT")
		}
		if tr.events&tgUpdate != 0 && tr.update {
			fired = append(fired, "UPDATE")
		}
		if tr.events&tgDelete != 0 && tr.delete {
			fired = append(fired, "DELETE")
		}
		if len(fired) == 0 || tr.definer {
			continue
		}
		if bodyDynamic.MatchString(bodyComment.ReplaceAllString(tr.body, "")) {
			p.t.Errorf("trigger %s on %s (fired by the role's %s) runs dynamic SQL (EXECUTE): its needs cannot be read from the body; write it as static statements, or make it SECURITY DEFINER with a fixed search_path", tr.name, tr.table, strings.Join(fired, "/"))
		}
		reported := map[need]bool{}
		for _, n := range triggerNeeds(tr.body) {
			name := strings.ToLower(n.object)
			if name == strings.ToLower(tr.newTable) || name == strings.ToLower(tr.oldTable) || reported[n] {
				continue
			}
			reported[n] = true
			var kind string
			if err := p.tx.QueryRow(p.ctx, `SELECT c.relkind::text FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace s ON s.oid = c.relnamespace WHERE s.nspname = $1 AND c.relname = $2`, p.Schema, name).Scan(&kind); errors.Is(err, pgx.ErrNoRows) {
				continue // not a relation of this schema: a function, a column alias
			} else if err != nil {
				p.t.Fatal(err)
			}
			var ok bool
			check := `SELECT has_any_column_privilege($1, ($2||'.'||$3)::regclass, $4)`
			switch {
			case n.privilege == "USAGE":
				check = `SELECT has_sequence_privilege($1, ($2||'.'||$3)::regclass, $4)`
			case n.privilege == "DELETE":
				check = `SELECT has_table_privilege($1, ($2||'.'||$3)::regclass, $4)`
			}
			if err := p.tx.QueryRow(p.ctx, check, p.Role, pgx.Identifier{p.Schema}.Sanitize(), pgx.Identifier{name}.Sanitize(), n.privilege).Scan(&ok); err != nil {
				p.t.Fatal(err)
			}
			if !ok {
				p.t.Errorf("trigger %s on %s (fired by the role's %s) needs %s on %s: grant it in %s", tr.name, tr.table, strings.Join(fired, "/"), n.privilege, name, p.file)
			}
		}
	}
}

// CoversSequences requires USAGE on every sequence the role advances without EXPLAIN seeing it:
// nextval('seq') in a query, and nextval column defaults (serial, not identity: PostgreSQL skips
// the check for identity columns) of tables the role may insert into.
func (p *Probe) CoversSequences(queries []Query) {
	p.t.Helper()
	used := map[string][]string{}
	for _, q := range queries {
		for _, m := range stmtNextval.FindAllStringSubmatch(q.SQL, -1) {
			used[m[1]] = append(used[m[1]], q.Name)
		}
	}
	rows, err := p.tx.Query(p.ctx, `SELECT c.relname, s.relname
FROM pg_catalog.pg_attrdef d
JOIN pg_catalog.pg_class c ON c.oid = d.adrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_depend dep ON dep.classid = 'pg_catalog.pg_attrdef'::regclass AND dep.objid = d.oid AND dep.refclassid = 'pg_catalog.pg_class'::regclass
JOIN pg_catalog.pg_class s ON s.oid = dep.refobjid AND s.relkind = 'S'
WHERE n.nspname = $1 AND has_any_column_privilege($2, c.oid, 'INSERT')`, p.Schema, p.Role)
	if err != nil {
		p.t.Fatal(err)
	}
	for rows.Next() {
		var table, sequence string
		if err := rows.Scan(&table, &sequence); err != nil {
			p.t.Fatal(err)
		}
		used[sequence] = append(used[sequence], "default of "+table)
	}
	if err := rows.Err(); err != nil {
		p.t.Fatal(err)
	}
	for sequence, by := range used {
		var ok bool
		err := p.tx.QueryRow(p.ctx, `SELECT has_sequence_privilege($1, ($2||'.'||$3)::regclass, 'USAGE')`, p.Role, pgx.Identifier{p.Schema}.Sanitize(), pgx.Identifier{sequence}.Sanitize()).Scan(&ok)
		if err != nil {
			p.t.Fatal(err)
		}
		if !ok {
			p.t.Errorf("%s needs USAGE ON SEQUENCE %s (used by %s)", p.file, sequence, strings.Join(dedupe(by), ", "))
		}
	}
}

// SchemaOnly returns a pool on db's current schema without public on its search path, so libraries
// that find their tables by name (River's migrator, Watermill) create and use them there, not in
// the shared public schema. Use it on a pgtest.IsolatedPool.
func SchemaOnly(t testing.TB, db *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	var schema string
	if err := db.QueryRow(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	cfg := db.Config()
	cfg.ConnConfig.RuntimeParams["search_path"] = pgx.Identifier{schema}.Sanitize()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// Committed creates a NOLOGIN role, applies roleFile to it for db's current schema and returns a
// pool whose sessions run as that role (SET ROLE on connect). The role and its grants are dropped
// at test end. Only setup and cleanup hold the schema ACL lock, never the returned pool.
func Committed(t testing.TB, db *pgxpool.Pool, roleFile, prefix string) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	role := prefix + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	quoted := pgx.Identifier{role}.Sanitize()
	var schema string
	var oid int32
	if err := db.QueryRow(ctx, `SELECT nspname, oid::int FROM pg_namespace WHERE nspname = current_schema()`).Scan(&schema, &oid); err != nil {
		t.Fatal(err)
	}
	execACL := func(sql string) error {
		// Taking the grant lock on a separate session can exhaust the pool:
		// every remaining connection may already be waiting for this writer.
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			if schema == "public" {
				if err := roleLock(ctx, tx, t.Name(), grantLockClass, grantLockShared, false); err != nil {
					return err
				}
			}
			if err := roleLock(ctx, tx, t.Name(), aclLockClass, oid, false); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, sql)
			return err
		})
	}
	if err := execACL("CREATE ROLE " + quoted + " NOLOGIN; " + Script(t, roleFile, schema, role)); err != nil {
		t.Fatalf("applying %s: %v", filepath.Base(roleFile), err)
	}
	t.Cleanup(func() {
		if err := execACL("DROP OWNED BY " + quoted + "; DROP ROLE " + quoted); err != nil {
			t.Errorf("dropping role %s: %v", role, err)
		}
	})
	cfg := db.Config()
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "SET ROLE "+quoted)
		return err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // registered after the drop, so it runs first
	return pool
}
