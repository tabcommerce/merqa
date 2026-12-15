package storefronturls

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// Identity is derived by the importer from the stable source item and version,
// never the installation, run, page number or cursor.
type MigrationRow struct {
	Identity string
	ImportRow
}

// ApplyMigration joins the authority/checkpoint transaction. The caller must
// roll it back on any error. Lock order: installation/connection, run, redirects.
func (e RedirectEditor) ApplyMigration(ctx context.Context, tx pgx.Tx, s RedirectScope, expected int64, rows []MigrationRow) (int64, error) {
	if !s.valid() || len(rows) > 50 {
		return 0, ErrRedirectInvalid
	}
	q := sqlc.New(tx)
	state, err := lockRedirects(ctx, q, s)
	if err != nil {
		return 0, err
	}
	if state.Revision != expected {
		return 0, ErrRedirectVersion
	}
	lookup := sqlc.RedirectImportReceiptsParams{SourceID: s.SourceID}
	for _, row := range rows {
		lookup.Keys = append(lookup.Keys, "migrator:"+row.Identity)
	}
	previous, err := q.RedirectImportReceipts(ctx, lookup)
	if err != nil {
		return 0, err
	}
	saved := make(map[string]string, len(previous))
	for _, r := range previous {
		saved[r.Key] = hex.EncodeToString(r.Intent)
	}
	record := sqlc.RedirectRecordImportParams{SourceID: s.SourceID}
	m := Mutation{}
	for i, row := range rows {
		b, err := json.Marshal(row.ImportRow)
		if err != nil {
			return 0, err
		}
		sum := sha256.Sum256(b)
		key, digest := lookup.Keys[i], hex.EncodeToString(sum[:])
		if old, ok := saved[key]; ok {
			if old != digest {
				return 0, ErrRedirectIntent
			}
			continue
		}
		record.Keys = append(record.Keys, key)
		record.Digests = append(record.Digests, digest)
		m.Rows = append(m.Rows, row.ImportRow)
	}
	if len(m.Rows) == 0 {
		return expected, nil
	}
	_, last, err := e.apply(ctx, tx, s, "import", m, state.LastID, nil, false)
	if err != nil {
		return 0, err
	}
	if err = q.RedirectRecordImport(ctx, record); err != nil {
		return 0, err
	}
	return expected + 1, publishRedirects(ctx, q, s, expected+1, last)
}
