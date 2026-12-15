package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgroles"
	"tabcommerce.io/platform/riverqueue"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	platformconfig "tabcommerce.io/platform/config"
)

// command is one parsed invocation: up, roles, version, down <n> or force <version>.
type command struct {
	name string
	n    int
}

const usage = "usage: db-migrator up | roles | down <n> | force <version> | version | check-down [--from <version>] (<steps> | --to <version>)"

// Historical migration directories may predate the job-wake migration.
const workTriggers = `DO $$ BEGIN
 IF to_regprocedure('public.install_store_work_triggers()') IS NOT NULL THEN
   PERFORM public.install_store_work_triggers();
 END IF;
END $$`

func parseCommand(args []string) (command, error) {
	if len(args) == 0 {
		return command{}, errors.New(usage)
	}
	switch args[0] {
	case "up", "roles", "version":
		return command{name: args[0]}, nil
	case "down":
		if len(args) < 2 {
			return command{}, errors.New("down needs a step count, e.g. down 1")
		}
		steps, err := strconv.Atoi(args[1])
		if err != nil || steps < 1 {
			return command{}, fmt.Errorf("invalid step count %q", args[1])
		}
		return command{name: "down", n: steps}, nil
	case "force":
		// After a failed migration the version stays dirty. The operator repairs the schema by hand,
		// then forces the version it now matches (-1: no migration applied).
		if len(args) < 2 {
			return command{}, errors.New("force needs the version the schema now matches, e.g. force 97")
		}
		version, err := strconv.Atoi(args[1])
		if err != nil || version < -1 {
			return command{}, fmt.Errorf("invalid version %q", args[1])
		}
		return command{name: "force", n: version}, nil
	default:
		return command{}, fmt.Errorf("unknown command %q; %s", args[0], usage)
	}
}

func Run(args []string) error {
	if len(args) > 0 && args[0] == "check-down" {
		if err := platformconfig.LoadDotEnv(); err != nil {
			return err
		}
		dir, err := filepath.Abs(platformconfig.String("MIGRATIONS_DIR", "../../db/migrations"))
		if err != nil {
			return err
		}
		return checkDown(args[1:], dir, func() (int, error) {
			dsn, err := platformconfig.Required("POSTGRES_DSN")
			if err != nil {
				return 0, err
			}
			return appliedVersion(context.Background(), dsn)
		}, os.Stdout)
	}
	cmd, err := parseCommand(args)
	if err != nil {
		return err
	}
	if err := platformconfig.LoadDotEnv(); err != nil {
		return err
	}
	dsn, err := platformconfig.Required("POSTGRES_DSN")
	if err != nil {
		return err
	}
	dir, err := filepath.Abs(platformconfig.String("MIGRATIONS_DIR", "../../db/migrations"))
	if err != nil {
		return err
	}

	// The grant files of the service roles sit beside the migrations (db/roles); DB_ROLES names the
	// roles they describe in this environment. Unset, as in development, no role is touched.
	rolesDir, err := filepath.Abs(platformconfig.String("ROLES_DIR", filepath.Join(dir, "..", "roles")))
	if err != nil {
		return err
	}
	grants, err := pgroles.Parse(platformconfig.String("DB_ROLES", ""))
	if err != nil {
		return err // before any migration runs
	}

	m, err := openMigrator(dir, MigrateURL(dsn, platformconfig.String("MIGRATE_LOCK_TIMEOUT", "10s")), cmd.name == "up")
	if err != nil {
		return fmt.Errorf("open migrations at %s: %w", dir, err)
	}
	defer m.Close()

	switch cmd.name {
	case "up":
		if err := report(m.Up()); err != nil {
			return err
		}
		ctx := context.Background()
		pool, err := pgxpool.New(ctx, dsn)
		if err != nil {
			return err
		}
		defer pool.Close()
		if err = eventbus.Initialize(ctx, pool, eventbus.Topic); err != nil {
			return err
		}
		if err = riverqueue.Migrate(ctx, pool, slog.New(slog.NewTextHandler(os.Stderr, nil))); err != nil {
			return err
		}
		// The two library-owned tables exist only after their initializers run.
		if _, err = pool.Exec(ctx, workTriggers); err != nil {
			return err
		}
		return afterMigrations(ctx, pool, rolesDir, grants)
	case "roles":
		// The grants alone, without migrating: after creating a role, or after editing a grant file.
		ctx := context.Background()
		pool, err := pgxpool.New(ctx, dsn)
		if err != nil {
			return err
		}
		defer pool.Close()
		return afterMigrations(ctx, pool, rolesDir, grants)
	case "down":
		return report(m.Steps(-cmd.n))
	case "force":
		if err := m.Force(cmd.n); err != nil {
			return err
		}
		fmt.Printf("version forced to %d\n", cmd.n)
		return nil
	default:
		version, dirty, err := m.Version()
		if errors.Is(err, migrate.ErrNilVersion) {
			fmt.Println("no migrations applied")
			return nil
		}
		if err != nil {
			return err
		}
		fmt.Printf("version %d dirty=%t\n", version, dirty)
		return nil
	}
}

// afterMigrations is what the owner does once the schema is current: the service roles' grants, then
// the indexes an interrupted reindex left.
func afterMigrations(ctx context.Context, pool *pgxpool.Pool, rolesDir string, grants []pgroles.Grant) error {
	if err := pgroles.Apply(ctx, pool, rolesDir, grants); err != nil {
		return err
	}
	_, err := pgroles.DropInterruptedReindexes(ctx, pool)
	return err
}

// MigrateURL maps a libpq-style DSN onto golang-migrate's pgx v5 driver scheme. lockTimeout
// (PostgreSQL interval text) becomes the session's lock_timeout unless the DSN sets one: a DDL
// statement queued behind a long query would otherwise block every later query on that table.
func MigrateURL(dsn, lockTimeout string) string {
	out := dsn
	for _, prefix := range []string{"postgres://", "postgresql://"} {
		if strings.HasPrefix(dsn, prefix) {
			out = "pgx5://" + strings.TrimPrefix(dsn, prefix)
		}
	}
	if lockTimeout == "" {
		return out
	}
	u, err := url.Parse(out)
	if err != nil {
		return out
	}
	q := u.Query()
	if q.Has("lock_timeout") {
		return out
	}
	q.Set("lock_timeout", lockTimeout)
	u.RawQuery = q.Encode()
	return u.String()
}

func report(err error) error {
	switch {
	case err == nil:
		fmt.Println("migrations applied")
		return nil
	case errors.Is(err, migrate.ErrNoChange):
		fmt.Println("no change")
		return nil
	case errors.Is(err, os.ErrNotExist):
		// An empty migrations directory surfaces as ErrNotExist from the source.
		fmt.Println("no migrations found")
		return nil
	default:
		return err
	}
}
