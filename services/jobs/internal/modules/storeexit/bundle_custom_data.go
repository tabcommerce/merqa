package storeexit

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

type customFact struct {
	Kind string          `json:"kind"`
	Fact json.RawMessage `json:"fact"`
}

func writeCustomData(ctx context.Context, q *sqlc.Queries, store uuid.UUID, cutoff time.Time, w io.Writer) (int64, error) {
	kinds := []string{"definition", "field", "entry", "company", "native_field", "native_doc", "command"}
	p := sqlc.ExitCustomDataPageParams{Cutoff: pgtype.Timestamptz{Time: cutoff, Valid: true}}
	return writeRows(w, func() ([]customFact, error) {
		for len(kinds) > 0 {
			p.Kind = kinds[0]
			rows, err := q.ExitCustomDataPage(ctx, p)
			if err != nil {
				return nil, err
			}
			if len(rows) == 0 {
				kinds = kinds[1:]
				p.AfterID, p.AfterOp, p.AfterKey = 0, "", ""
				continue
			}
			page := make([]customFact, len(rows))
			for i, row := range rows {
				page[i] = customFact{p.Kind, row.Fact}
			}
			last := rows[len(rows)-1]
			p.AfterID, p.AfterOp, p.AfterKey = last.ID, last.Op, last.Key
			return page, nil
		}
		return nil, nil
	})
}

func restoreCustomData(ctx context.Context, q *exitrestore.Queries, store uuid.UUID, cutoff time.Time, r io.Reader, want int64) error {
	usage := exitrestore.RestoreCustomUsageParams{}
	err := restoreRows(r, want, func(row customFact) bool {
		if row.Kind == "" {
			return false
		}
		if row.Kind == "native_field" {
			// An absent restriction must not become an empty list during SQL restore.
			var field struct {
				CopyToOrder *bool    `json:"copy_to_order"`
				Targets     []int64  `json:"targets"`
				Choices     []string `json:"choices"`
			}
			return json.Unmarshal(row.Fact, &field) == nil && field.CopyToOrder != nil && field.Targets != nil && field.Choices != nil
		}
		if row.Kind == "entry" || row.Kind == "native_doc" {
			// Count the canonical logical payload used by the writer, not jsonb
			// display whitespace, the surrounding archive record or disk blocks.
			var entry struct {
				Values  map[string]json.RawMessage
				Deleted *time.Time
			}
			if json.Unmarshal(row.Fact, &entry) != nil || entry.Values == nil {
				return false
			}
			if entry.Deleted != nil {
				return true
			}
			b, err := json.Marshal(entry.Values)
			if err != nil {
				return false
			}
			usage.UsedRows++
			usage.UsedBytes += int64(len(b))
		}
		return true
	}, func(batch []byte, count int) error {
		n, err := q.RestoreCustomFacts(ctx, exitrestore.RestoreCustomFactsParams{Batch: batch, Cutoff: pgtype.Timestamptz{Time: cutoff, Valid: true}})
		if err == nil && n != int64(count) {
			return ErrInvalidBundle
		}
		return err
	})
	if err != nil || usage.UsedRows == 0 || checking(r) {
		return err
	}
	if err := q.RebuildCustomEdges(ctx); err != nil {
		return err
	}
	if err := q.RebuildCustomTextIndex(ctx); err != nil {
		return err
	}
	return q.RestoreCustomUsage(ctx, usage)
}
