// Package annotationcopy joins a stopped copy of the pre-release order
// history to the shared media history. Only the offline command links it.
package annotationcopy

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/golang-migrate/migrate/v4/database"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/db-migrator/internal/mediarefs"
)

const (
	sourceDigest = "dd333a5567022151fb21692da0006186fa19f7ff4d2ec9ee79a6689c668ebc5a"
	mediaDigest  = "46b21f3662522f274880530dadf4ff1381ae203076c667b4047030a22b65ca40"
)

func verifiedMedia(dir, sourceSum string) ([]byte, error) {
	ledger, err := os.ReadFile(sourceSum)
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(ledger)) != sourceDigest {
		return nil, errors.New("unrecognized source migration ledger")
	}
	// The two branches shared versions 1..59. Every subsequent order file
	// moved forward exactly one position, without a change to its contents.
	for line := range strings.Lines(string(ledger)) {
		want, name, _ := strings.Cut(strings.TrimSpace(line), "  ")
		v, err := strconv.Atoi(name[:6])
		if err != nil {
			return nil, err
		}
		if v >= 60 {
			name = fmt.Sprintf("%06d%s", v+1, name[6:])
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if fmt.Sprintf("%x", sha256.Sum256(raw)) != want {
			return nil, fmt.Errorf("migration checksum mismatch: %s", name)
		}
	}
	body, err := os.ReadFile(filepath.Join(dir, "000060_shared_media.up.sql"))
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(body)) != mediaDigest {
		return nil, errors.New("shared media checksum mismatch")
	}
	return body, nil
}

//go:embed preflight.sql
var preflight string

//go:embed publish.sql
var publish string

// Convert applies only the missing media step. The caller supplies an
// independent destination DSN and the expected database and store identity.
func Convert(ctx context.Context, dsn, dbName, store, dir, sourceSum string) error {
	if dsn == "" || dbName == "" || store == "" || sourceSum == "" || dir == "" {
		return errors.New("need MERQA_OFFLINE_DSN, database, store ID, migration directory and source ledger")
	}
	body, err := verifiedMedia(dir, sourceSum)
	if err != nil {
		return err
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	// golang-migrate's pgx URL driver uses the leading slash in the path.
	lock, err := database.GenerateAdvisoryLockId("/"+dbName, "public", "schema_migrations")
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		const fence = `SELECT current_database()=$1 AND current_schema()='public'
   AND pg_try_advisory_xact_lock($2::text::bigint)
   AND NOT EXISTS (SELECT FROM pg_stat_activity WHERE datname=current_database()
       AND pid<>pg_backend_pid() AND backend_type='client backend')`
		var ok bool
		if err := tx.QueryRow(ctx, fence, dbName, lock).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return errors.New("expected an isolated database copy with no other clients")
		}
		const freeze = `SET LOCAL lock_timeout='10s';
   SET LOCAL search_path=pg_catalog,pg_temp;
   LOCK TABLE public.schema_migrations, public.store_identity IN ACCESS EXCLUSIVE MODE NOWAIT`
		if _, err := tx.Exec(ctx, freeze); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, preflight, store).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return errors.New("expected matching store identity and clean annotation history at 71")
		}
		if _, err := tx.Exec(ctx, mediarefs.Check); err != nil {
			return err
		}
		// setval in the original media migration is nontransactional. Restart
		// the allocator in this transaction first so a rollback restores it.
		const protect = `DO $$ DECLARE n bigint; called boolean; BEGIN
    SELECT last_value,is_called INTO n,called FROM commerce.media_files_id_seq;
    EXECUTE format('ALTER SEQUENCE commerce.media_files_id_seq RESTART WITH %s',n);
    PERFORM setval('commerce.media_files_id_seq', n, called);
   END $$`
		if _, err := tx.Exec(ctx, protect); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(body)); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, publish)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errors.New("shared media conversion could not be verified")
		}
		return nil
	})
}
