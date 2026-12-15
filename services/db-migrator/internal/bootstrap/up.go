package bootstrap

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database"
	"github.com/jackc/pgx/v5/pgconn"
)

// The migrate library holds the PostgreSQL advisory lock across SetVersion and Run.
// Use its same pinned connection for recovery. A pre-existing dirty version never reaches Run.
type upDriver struct {
	database.Driver
	target int
}

func openMigrator(dir, dsn string, up bool) (*migrate.Migrate, error) {
	if !up {
		return migrate.New("file://"+dir, dsn)
	}
	drv, err := database.Open(dsn)
	if err != nil {
		return nil, err
	}
	m, err := migrate.NewWithDatabaseInstance("file://"+dir, "pgx5", &upDriver{Driver: drv})
	if err != nil {
		_ = drv.Close()
	}
	return m, err
}

func (d *upDriver) SetVersion(version int, dirty bool) error {
	d.target = version
	if version > 1 && dirty {
		prev, wasDirty, err := d.Driver.Version()
		if err != nil {
			return err
		}
		if wasDirty || prev != version-1 {
			return fmt.Errorf("cannot append version %d to version %d (dirty=%t)", version, prev, wasDirty)
		}
	}
	err := d.Driver.SetVersion(version, dirty)
	if err != nil && version > 1 {
		return recoveryRequired(err)
	}
	return err
}

func (d *upDriver) Run(body io.Reader) error {
	if d.target <= 1 {
		return d.Driver.Run(body)
	} // frozen baseline supplies its own BEGIN/COMMIT
	run := func(sql string) error { return d.Driver.Run(strings.NewReader(sql)) }
	if err := run("BEGIN; SAVEPOINT merqa_append_start"); err != nil {
		return recoveryRequired(err)
	}
	if err := d.Driver.Run(body); err != nil {
		// Reaching the savepoint proves the body stayed in the original transaction.
		if rollback := run("ROLLBACK TO SAVEPOINT merqa_append_start; ROLLBACK"); rollback != nil {
			return recoveryRequired(errors.Join(err, rollback))
		}
		return d.afterRollback(err)
	}
	if err := run("RELEASE SAVEPOINT merqa_append_start"); err != nil {
		return recoveryRequired(err)
	}
	if err := run("COMMIT"); err != nil {
		// A deferred constraint or serialization failure can reject COMMIT itself.
		// Only act on a definitive rejection received from the locked session.
		if !commitRejected(err) {
			return recoveryRequired(err)
		}
		if rollback := run("ROLLBACK"); rollback != nil {
			return recoveryRequired(errors.Join(err, rollback))
		}
		return d.afterRollback(err)
	}
	return nil
}

func commitRejected(err error) bool {
	// migrate's pgx driver returns database.Error by value, without Unwrap.
	var driverErr database.Error
	var pgErr *pgconn.PgError
	if !errors.As(err, &driverErr) || !errors.As(driverErr.OrigErr, &pgErr) {
		return false
	}
	return pgErr.SeverityUnlocalized == "ERROR" && !strings.HasPrefix(pgErr.Code, "08") && pgErr.Code != "40003"
}

func recoveryRequired(err error) error {
	return fmt.Errorf("migration outcome needs recovery: restore the pre-upgrade backup before restarting the old image: %w", err)
}

func (d *upDriver) afterRollback(cause error) error {
	version, dirty, err := d.Driver.Version()
	if err == nil && (version != d.target || !dirty) {
		err = fmt.Errorf("unexpected migration state %d (dirty=%t)", version, dirty)
	}
	if err == nil {
		err = d.Driver.SetVersion(version-1, false)
	}
	if err != nil {
		return recoveryRequired(errors.Join(cause, err))
	}
	return cause
}
