package forms

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

func safeCell(s string) string {
	trim := strings.TrimSpace(s)
	if strings.HasPrefix(s, "\t") || strings.HasPrefix(s, "\r") || strings.HasPrefix(s, "\n") || len(trim) > 0 && strings.ContainsRune("=+-@", rune(trim[0])) {
		return "'" + s
	}
	return s
}
func (s *Service) Export(ctx context.Context, id int64, w io.Writer) error {
	return pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		d, err := merchant(q.GetForm(ctx, id))
		if err != nil {
			return err
		}
		keys, err := q.HistoricalFormKeys(ctx, id)
		if err != nil {
			return err
		}
		var columns []string
		seen := map[string]bool{}
		for _, f := range d.Fields {
			columns = append(columns, f.ID)
			seen[f.ID] = true
		}
		for _, k := range keys {
			if !seen[k] {
				columns = append(columns, k)
			}
		}
		writer := csv.NewWriter(w)
		header := []string{"submission_id", "created_at"}
		for _, k := range columns {
			header = append(header, safeCell(k))
		}
		if err = writer.Write(header); err != nil {
			return err
		}
		var cursor int64
		for {
			rows, err := q.ListFormSubmissions(ctx, sqlc.ListFormSubmissionsParams{FormID: id, BeforeID: cursor, PageSize: 250})
			if err != nil {
				return err
			}
			for _, r := range rows {
				var values map[string]json.RawMessage
				if err = json.Unmarshal(r.ValuesJson, &values); err != nil {
					return err
				}
				record := []string{strconv.FormatInt(r.ID, 10), r.CreatedAt.UTC().Format(time.RFC3339Nano)}
				for _, k := range columns {
					raw := values[k]
					v := string(raw)
					if len(raw) > 0 && raw[0] == '"' {
						if err = json.Unmarshal(raw, &v); err != nil {
							return err
						}
					}
					record = append(record, safeCell(v))
				}
				if err = writer.Write(record); err != nil {
					return err
				}
				cursor = r.ID
			}
			writer.Flush()
			if err = writer.Error(); err != nil {
				return err
			}
			if len(rows) < 250 {
				return nil
			}
		}
	})
}
