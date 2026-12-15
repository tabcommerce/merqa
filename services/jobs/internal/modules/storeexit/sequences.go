package storeexit

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
)

// Only sequences owned by included business tables participate. The catalog
// supplies quoted identifiers; the archive supplies positions only.
func ownedSequences(ctx context.Context, tx pgx.Tx) ([]exitrestore.ArchiveOwnedSequencesRow, error) {
	tables := slices.Clone(instanceTables)
	for _, codec := range bundleCodecs {
		for _, t := range strings.Split(codec.relation, ",") {
			if !strings.Contains(t, ".") {
				t = "public." + t
			}
			tables = append(tables, t)
		}
	}
	return exitrestore.New(tx).ArchiveOwnedSequences(ctx, tables)
}

func snapshotSequences(ctx context.Context, tx pgx.Tx) (map[string]int64, error) {
	seqs, err := ownedSequences(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(seqs))
	for _, s := range seqs {
		out[s.SequenceName] = s.NextValue
	}
	return out, nil
}

func restoreSequences(ctx context.Context, tx pgx.Tx, values map[string]int64) error {
	seqs, err := ownedSequences(ctx, tx)
	if err != nil {
		return err
	}
	if len(values) != len(seqs) {
		return ErrInvalidBundle
	}
	if len(seqs) == 0 {
		return nil
	}
	// A codec can insert explicit IDs and advance a shared allocator. Read all
	// column maxima together and keep the furthest of the three positions.
	maxima := make([]string, len(seqs))
	for i, s := range seqs {
		if values[s.SequenceName] < 1 || s.IncrementBy < 1 {
			return ErrInvalidBundle
		}
		maxima[i] = fmt.Sprintf("(SELECT coalesce(max(%s)::bigint+%d,1) FROM %s)", s.ColumnName, s.IncrementBy, s.RelationName)
	}
	var high []int64
	if err := tx.QueryRow(ctx, "SELECT ARRAY["+strings.Join(maxima, ",")+"]").Scan(&high); err != nil {
		return err
	}
	for i, s := range seqs {
		seqs[i].NextValue = max(s.NextValue, values[s.SequenceName], high[i])
	}
	return restartSequences(ctx, tx, seqs)
}

// Restarting inside this transaction makes subsequent codec setval calls
// rollback-safe, including a failure at COMMIT.
func protectSequences(ctx context.Context, tx pgx.Tx) error {
	seqs, err := ownedSequences(ctx, tx)
	if err != nil {
		return err
	}
	return restartSequences(ctx, tx, seqs)
}

func restartSequences(ctx context.Context, tx pgx.Tx, seqs []exitrestore.ArchiveOwnedSequencesRow) error {
	if len(seqs) == 0 {
		return nil
	}
	var batch pgx.Batch
	for _, s := range seqs {
		batch.Queue(fmt.Sprintf("ALTER SEQUENCE %s RESTART WITH %d", s.SequenceName, s.NextValue))
	}
	return tx.SendBatch(ctx, &batch).Close()
}
