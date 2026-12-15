package fence

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
)

// The administrator only provisions and cleans up the fixture. The migration,
// lease acquisition and pending payment write use three distinct real logins.
func TestTakeoverWithRestrictedMigrationAndPaymentLogins(t *testing.T) {
	ctx := t.Context()
	admin := pgtest.Pool(t)
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	owner, core, pay := "migrate_"+suffix, "core_"+suffix, "pay_"+suffix
	database := "fence_" + suffix
	password := uuid.NewString()
	exec := func(pool *pgxpool.Pool, sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	cleanup := func(sql string) {
		t.Cleanup(func() {
			if _, err := admin.Exec(context.Background(), sql); err != nil {
				t.Error(err)
			}
		})
	}
	for _, role := range []string{owner, core, pay} {
		exec(admin, "CREATE ROLE "+role+" LOGIN NOSUPERUSER NOCREATEROLE NOCREATEDB PASSWORD '"+password+"'")
		cleanup("DROP ROLE " + role)
	}
	exec(admin, "CREATE DATABASE "+database+" OWNER "+owner+" TEMPLATE template0")
	cleanup("DROP DATABASE " + database + " WITH (FORCE)")
	connect := func(role string, slots []Ownership) *pgxpool.Pool {
		t.Helper()
		cfg := admin.Config()
		cfg.ConnConfig.Database = database
		if role != admin.Config().ConnConfig.User {
			cfg.ConnConfig.User, cfg.ConnConfig.Password = role, password
		}
		if len(slots) != 0 {
			Attach(cfg, slots, func(error) {})
		}
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		return pool
	}
	exec(admin, "GRANT merqa_runtime_fencer TO "+owner+" WITH INHERIT FALSE, SET TRUE")
	migration := connect(owner, nil)
	for _, direction := range []string{"up", "down", "up"} {
		ddl, err := os.ReadFile("../../../../db/migrations/000001_initial_standalone." + direction + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		exec(migration, string(ddl))
	}
	exec(admin, "REVOKE merqa_runtime_fencer FROM "+owner)
	exec(migration, "GRANT SELECT, INSERT, UPDATE ON public.runtime_lease TO "+core)
	exec(migration, "GRANT EXECUTE ON FUNCTION public.retire_runtime_sessions(text,text,bigint) TO "+core)
	exec(migration, "GRANT SELECT(holder,fence) ON public.runtime_lease TO "+pay)
	exec(migration, "CREATE TABLE public.fence_payment_probe(value int); GRANT INSERT ON public.fence_payment_probe TO "+pay)
	var elevated bool
	if err := migration.QueryRow(ctx, "SELECT pg_has_role(current_user,'pg_read_all_stats','MEMBER') OR pg_has_role(current_user,'pg_signal_backend','MEMBER')").Scan(&elevated); err != nil || elevated {
		t.Fatalf("migration login privileges: elevated=%t err=%v", elevated, err)
	}

	runtime := connect(core, nil)
	old := ForRole(runtime, time.Minute, "web")
	if err := old.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	payment := connect(pay, old.Slots())
	tx, err := payment.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "INSERT INTO public.fence_payment_probe VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	exec(migration, "UPDATE public.runtime_lease SET expires_at='-infinity'")
	// Only this database's function changes ownership. The cluster-wide
	// privileges of other stores and tests stay intact.
	fixtureAdmin := connect(admin.Config().ConnConfig.User, nil)
	exec(fixtureAdmin, "ALTER FUNCTION public.retire_runtime_sessions(text,text,bigint) OWNER TO "+owner)
	successor := ForRole(runtime, time.Minute, "web")
	if err := successor.Acquire(ctx); err == nil || !strings.Contains(err.Error(), "runtime fencing") {
		t.Fatalf("unsafe function ownership should reject startup with a fencing error, got %v", err)
	}
	var epoch int64
	if err := migration.QueryRow(ctx, "SELECT fence FROM public.runtime_lease WHERE slot='web'").Scan(&epoch); err != nil || epoch != old.Slots()[0].Epoch {
		t.Fatalf("failed preflight changed lease: epoch=%d err=%v", epoch, err)
	}
	exec(fixtureAdmin, "ALTER FUNCTION public.retire_runtime_sessions(text,text,bigint) OWNER TO merqa_runtime_fencer")
	if err := successor.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err == nil {
		t.Fatal("previous payment transaction survived successful takeover")
	}
	var count int
	if err := migration.QueryRow(ctx, "SELECT count(*) FROM public.fence_payment_probe").Scan(&count); err != nil || count != 0 {
		t.Fatalf("payment writes after takeover: count=%d err=%v", count, err)
	}
	if err := payment.Ping(ctx); !errors.Is(err, ErrLost) {
		t.Fatalf("old payment login reconnected: %v", err)
	}
	fresh := connect(pay, successor.Slots())
	exec(fresh, "INSERT INTO public.fence_payment_probe VALUES(2)")
	for _, capability := range []string{"pg_read_all_stats", "pg_signal_backend"} {
		t.Run(capability, func(t *testing.T) {
			// Uncommitted ACL changes are visible only to this probe.
			tx, err := fixtureAdmin.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			if _, err := tx.Exec(ctx, "REVOKE "+capability+" FROM merqa_runtime_fencer"); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+core); err != nil {
				t.Fatal(err)
			}
			if err := checkRetirementAuthority(ctx, tx); err == nil || !strings.Contains(err.Error(), "runtime fencing") {
				t.Fatalf("startup with missing %s: %v", capability, err)
			}
			slot := successor.Slots()[0]
			_, err = tx.Exec(ctx, "SELECT public.retire_runtime_sessions($1,$2,$3)", slot.Slot, slot.Holder, slot.Epoch)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42501" || !strings.Contains(pgErr.Message, "runtime fencing") {
				t.Fatalf("missing %s: %v", capability, err)
			}
		})
	}
}

func TestUnretirableSessionLeavesEpochUnchanged(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	var super bool
	if err := db.QueryRow(t.Context(), "SELECT rolsuper FROM pg_roles WHERE rolname=current_user").Scan(&super); err != nil {
		t.Fatal(err)
	}
	if !super {
		t.Skip("requires a protected superuser backend")
	}
	old := New(db, time.Minute)
	if err := old.Acquire(t.Context()); err != nil {
		t.Fatal(err)
	}
	cfg := db.Config()
	Attach(cfg, old.Slots(), func(error) {})
	protected, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer protected.Close()
	if err := protected.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), "UPDATE public.runtime_lease SET expires_at='-infinity'"); err != nil {
		t.Fatal(err)
	}
	successor := New(db, time.Minute)
	if err := successor.Acquire(t.Context()); err == nil || !strings.Contains(err.Error(), "runtime fencing") {
		t.Fatalf("protected backend should reject takeover: %v", err)
	}
	var epoch int64
	if err := db.QueryRow(t.Context(), "SELECT fence FROM public.runtime_lease WHERE slot='worker'").Scan(&epoch); err != nil || epoch != old.Slots()[0].Epoch {
		t.Fatalf("failed retirement published epoch %d: %v", epoch, err)
	}
}
