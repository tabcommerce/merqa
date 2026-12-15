// Package discountcodes issues discount codes in durable checkpointed chunks.
package discountcodes

import (
	"context"
	"crypto/rand"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

type Args struct {
	BatchID int64 `json:"batch_id"`
}

func (Args) Kind() string { return "discount_codes" }

type Worker struct {
	river.WorkerDefaults[Args]
	db *pgxpool.Pool
}

func New(db *pgxpool.Pool) *Worker { return &Worker{db: db} }
func (w *Worker) Work(ctx context.Context, job *river.Job[Args]) error {
	return w.run(ctx, job.Args.BatchID)
}
func (w *Worker) run(ctx context.Context, id int64) error {
	for {
		done, err := w.chunk(ctx, id)
		if err != nil || done {
			return err
		}
	}
}

const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

func candidates(count, length int32, prefix string) []string {
	entropy := make([]byte, count*length)
	rand.Read(entropy)
	codes := make([]string, count)
	for i := range codes {
		suffix := entropy[int32(i)*length : int32(i+1)*length]
		for j, b := range suffix {
			suffix[j] = alphabet[b&31]
		}
		codes[i] = prefix + string(suffix)
	}
	return codes
}

func (w *Worker) chunk(ctx context.Context, id int64) (bool, error) {
	done := false
	err := pgx.BeginFunc(ctx, w.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		b, err := q.LockDiscountBatch(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			done = true
			return nil
		}
		if err != nil {
			return err
		}
		if b.Status == "completed" || b.Status == "failed" {
			done = true
			return nil
		}
		fail := func(reason string) error {
			done = true
			return q.FailDiscountBatch(ctx, sqlc.FailDiscountBatchParams{ID: id, Failure: pgtype.Text{String: reason, Valid: true}})
		}
		if b.RuleStatus == "archived" {
			return fail("rule_archived")
		}
		target := min(b.Generated+1000, b.Total)
		// Each retry inserts the entire missing set after unique-key collisions.
		attemptsLeft := 16
		for attemptsLeft > 0 && b.Generated < target {
			attemptsLeft--
			codes := candidates(target-b.Generated, b.Length, b.Prefix)
			n, err := q.InsertBatchCodes(ctx, sqlc.InsertBatchCodesParams{DiscountID: b.DiscountID, BatchID: id, Codes: codes})
			if err != nil {
				return err
			}
			b.Generated += int32(n)
		}
		if err := q.AdvanceDiscountBatch(ctx, sqlc.AdvanceDiscountBatchParams{ID: id, Generated: b.Generated}); err != nil {
			return err
		}
		if b.Generated < target {
			return fail("code_space_exhausted")
		}
		done = b.Generated == b.Total
		return nil
	})
	return done, err
}
