package bootstrap

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database"
	"github.com/jackc/pgx/v5/pgconn"
	"tabcommerce.io/db-migrator/internal/mediarefs"
)

// The migrate library holds the PostgreSQL advisory lock across SetVersion and Run.
// Use its same pinned connection for recovery. A pre-existing dirty version never reaches Run.
type upDriver struct {
	database.Driver
	target         int
	checkedRefunds bool
}

// An unreleased branch numbered order annotations through business orders
// 60..71 without shared media. Check under the migration lock, before either
// direction marks a version dirty. Never infer the missing steps by number.
type historyDriver struct{ database.Driver }

func (d historyDriver) Version() (int, bool, error) {
	v, dirty, err := d.Driver.Version()
	if err != nil || dirty || v < 60 || v > 72 {
		return v, dirty, err
	}
	const check = `DO $$
	BEGIN
		IF to_regclass('commerce.product_media') IS NULL
			OR to_regprocedure('commerce.product_images(bigint)') IS NULL
			OR to_regprocedure('commerce.product_cover_url(bigint)') IS NULL
			OR to_regprocedure('commerce.media_image(bigint)') IS NULL
			OR EXISTS (SELECT FROM pg_attribute WHERE attrelid = 'commerce.products'::regclass
				AND attname = 'images' AND NOT attisdropped)
			OR EXISTS (
				SELECT FROM (VALUES ('product_variants'), ('product_brands'), ('collections'), ('content_entries')) t(tbl)
				WHERE NOT EXISTS (SELECT FROM pg_attribute WHERE attrelid=to_regclass('commerce.'||t.tbl)
					AND attname='image_id' AND atttypid='bigint'::regtype AND NOT attisdropped))
			OR EXISTS (
				SELECT FROM public.schema_migrations m CROSS JOIN (VALUES
					(61,'archived','boolean'), (61,'tags','text[]'),
					(70,'guest_checkout','boolean'), (72,'business_purchase','jsonb')
				) marker(min_version,col,typ)
				WHERE (m.version >= marker.min_version) IS DISTINCT FROM EXISTS (
					SELECT FROM pg_attribute WHERE attrelid='commerce.orders'::regclass
					AND attname=marker.col AND atttypid=to_regtype(marker.typ) AND attnotnull AND NOT attisdropped)
			) THEN
			RAISE EXCEPTION 'incompatible migration history';
		END IF;
	END $$`
	if err := d.Driver.Run(strings.NewReader(check)); err != nil {
		return v, dirty, fmt.Errorf("cannot verify shared media migration at version %d; check the source history before migrating: %w", v, err)
	}
	return v, dirty, nil
}

func openMigrator(dir, dsn string, up bool) (*migrate.Migrate, error) {
	drv, err := database.Open(dsn)
	if err != nil {
		return nil, err
	}
	drv = historyDriver{drv}
	if up {
		drv = &upDriver{Driver: drv}
	}
	m, err := migrate.NewWithDatabaseInstance("file://"+dir, "pgx5", drv)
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
		// Check the stopped source before the first pending step can discard
		// legacy evidence. A check before source attribution cannot validate
		// warehouse credits against individual refunds. Repeat it under the
		// same lock once the classification is committed, before marking the
		// next version dirty.
		if prev >= 59 && (!d.checkedRefunds || prev == refundSourceVersion) {
			check := `DO $preflight$ DECLARE invalid bigint; BEGIN
    SELECT * INTO invalid FROM (` + refundPreflight(prev) + `) problems;
    IF invalid<>0 THEN
     RAISE EXCEPTION '% orders require review of refund tax, quantities, warehouse sources or amounts; run the offline commerce audit before upgrading', invalid;
    END IF;
   END $preflight$`
			if err := d.Driver.Run(strings.NewReader(check)); err != nil {
				return fmt.Errorf("refund preflight at version %d: %w", prev, err)
			}
			d.checkedRefunds = true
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
	if d.target == 60 {
		body = io.MultiReader(strings.NewReader(mediarefs.Check+"\n"), body)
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
