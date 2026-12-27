package storeexit

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
)

// These are the owner-only records whose merchant-facing projection omits
// authority or is informational. Order parents before children. Relation names
// are compiled into the binary and never interpolated from archive metadata.
var instanceTables = []string{
	"public.users",
	"public.stores",
	"public.store_exit",
	"public.store_markets",
	"public.shipping_options",
	"public.domains",
	"public.custom_domains",
	"public.inplace_origins",
	"public.team_roles",
	"public.team_members",
	"public.team_invitations",
	"public.memberships",
	"public.integration_tokens",
	"public.external_apps",
	"public.external_app_releases",
	"public.external_app_placements",
	"public.theme_revision_placements",
	"public.application_installations",
	"public.audit_events",
	"public.font_families",
	"public.font_faces",
	"public.notification_settings",
	"public.notification_templates",
	"public.notification_template_texts",
	"public.notification_deliveries",
	"public.email_feedback_settings",
	"public.email_suppressions",
	"public.review_settings",
	"public.merchant_media_usage",
	"public.merchant_media_uploads",
	"public.merchant_media_retention",
	"public.theme_publications",
	"public.theme_schedules",
	"public.store_payment_connections",
	"commerce.payment_grants",
	"commerce.recurring_bindings",
	"commerce.purchase_attempts",
	"commerce.checkout_attempts",
	"commerce.checkout_commands",
	"commerce.checkout_cart_commits",
	"commerce.order_operation_receipts",
	"commerce.inventory_operation_receipts",
	"commerce.payment_captures",
	"commerce.payment_refunds",
	"public.exit_payment_facts",
}

type instanceModeKey struct{}

func WithInstance(ctx context.Context) context.Context {
	return context.WithValue(ctx, instanceModeKey{}, true)
}
func instanceName(table string) string {
	return "instance-" + strings.ReplaceAll(table, ".", "-") + ".json"
}

func writeInstanceRows(ctx context.Context, tx pgx.Tx, table string, exporting bool, out io.Writer) (int64, error) {
	where := ""
	switch table {
	case "public.application_installations":
		// Pending deliveries are ephemeral. Never strand a notice's sealed
		// destination or a reference to a purged integration on restore.
		where = " WHERE topics<>ARRAY['app.uninstalled'] AND NOT EXISTS (SELECT FROM public.external_apps a WHERE a.token_id=t.token_id AND a.purge_at<=now())"
	case "public.external_app_releases":
		where = " WHERE EXISTS (SELECT FROM public.external_apps a WHERE a.id=t.app_id AND (a.purge_at IS NULL OR a.purge_at>now()))"
	case "public.external_apps":
		where = " WHERE purge_at IS NULL OR purge_at > now()"
	case "public.integration_tokens":
		if !exporting {
			break
		}
		where = " WHERE kind='owner' OR EXISTS (SELECT FROM public.external_apps a WHERE a.token_id=t.id AND (a.purge_at IS NULL OR a.purge_at>now()))"
	case "public.font_families":
		where = " WHERE scope='store'"
	case "public.font_faces":
		where = " WHERE EXISTS(SELECT FROM public.font_families a WHERE a.id=t.family_id AND a.scope='store')"
	case "commerce.inventory_operation_receipts":
		// Preserve committed command identities, never an unused prepare permit.
		where = " WHERE status='applied'"
	case "public.notification_deliveries":
		where = " WHERE state NOT IN ('pending','sending')"
	case "public.merchant_media_uploads":
		where = " WHERE state='ready'"
	}
	// Canonical jsonb ordering also covers tables whose natural key has locale-sensitive text.
	rows, err := tx.Query(ctx, "SELECT to_jsonb(t) FROM "+table+" t"+where+" ORDER BY to_jsonb(t)")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	return writeRows(out, func() ([]json.RawMessage, error) {
		if !rows.Next() {
			return nil, rows.Err()
		}
		var raw json.RawMessage
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		return []json.RawMessage{raw}, nil
	})
}

func stageInstance(ctx context.Context, tx pgx.Tx, spool string) ([]bundleMember, error) {
	members := make([]bundleMember, 0, len(instanceTables))
	for _, table := range instanceTables {
		name := instanceName(table)
		f, err := os.Create(filepath.Join(spool, name))
		if err != nil {
			return nil, err
		}
		w := bufio.NewWriter(f)
		n, err := writeInstanceRows(ctx, tx, table, true, w)
		if err = errors.Join(err, w.Flush(), f.Close()); err != nil {
			return nil, fmt.Errorf("export %s: %w", table, err)
		}
		members = append(members, bundleMember{bundleFile: bundleFile{Name: name}, Relation: table, Rows: n})
	}
	return members, nil
}

// Rehydrate full records after checking the portable projections. Database
// constraints stay active. Suppress user triggers on these supplemental writes:
// these are already-committed facts, not new orders, notifications or charges.
func restoreInstance(ctx context.Context, tx pgx.Tx, spool string, members []bundleMember) error {
	if len(members) == 0 {
		return nil
	}
	rows, err := exitrestore.New(tx).ArchiveInsertColumns(ctx, instanceTables)
	if err != nil {
		return err
	}
	columns := make(map[string]string, len(rows))
	for _, row := range rows {
		columns[row.Relation] = row.Columns
	}
	for i, member := range members {
		table := instanceTables[i]
		cols := columns[table]
		if cols == "" {
			return fmt.Errorf("missing insert columns for %s", table)
		}
		if err := restoreInstanceTable(ctx, tx, table, cols, spool, member); err != nil {
			return fmt.Errorf("restore %s: %w", table, err)
		}
	}
	return nil
}
func restoreInstanceTable(ctx context.Context, tx pgx.Tx, table, cols, spool string, m bundleMember) error {
	// The portable projection synthesizes these rows. Replace just those that
	// belong to this uncommitted restore transaction.
	replace := table == "public.stores" || table == "public.merchant_media_usage" || table == "public.exit_payment_facts"
	if m.Rows == 0 && !replace {
		return nil
	}
	// These relations have only constraint triggers. ALTER TABLE would
	// reject pending deferred checks on the app/token pair or the parent order and inventory identities.
	suppress := table != "public.integration_tokens" && table != "public.external_apps" && table != "commerce.order_operation_receipts" && table != "commerce.inventory_operation_receipts"
	if suppress {
		if _, err := tx.Exec(ctx, "ALTER TABLE "+table+" DISABLE TRIGGER USER"); err != nil {
			return err
		}
	}
	if replace {
		if err := exitrestore.New(tx).ClearArchiveProjection(ctx, table); err != nil {
			return err
		}
	}
	f, err := os.Open(filepath.Join(spool, m.Name))
	if err != nil {
		return err
	}
	defer f.Close()
	stmt := "INSERT INTO " + table + " (" + cols + ") OVERRIDING SYSTEM VALUE SELECT " + cols + " FROM jsonb_populate_recordset(NULL::" + table + ",$1::jsonb)"
	err = restoreRows(f, m.Rows, func(raw json.RawMessage) bool { return len(raw) > 0 && raw[0] == '{' }, func(batch []byte, n int) error {
		tag, err := tx.Exec(ctx, stmt, batch)
		if err == nil && tag.RowsAffected() != int64(n) {
			return ErrInvalidBundle
		}
		return err
	})
	if err != nil {
		return err
	}
	if suppress {
		if _, err = tx.Exec(ctx, "ALTER TABLE "+table+" ENABLE TRIGGER USER"); err != nil {
			return err
		}
	}
	h := sha256.New()
	rows, err := writeInstanceRows(ctx, tx, table, false, h)
	if err != nil {
		return err
	}
	if rows != m.Rows || fmt.Sprintf("%x", h.Sum(nil)) != m.SHA256 {
		return ErrInvalidBundle
	}
	return nil
}
