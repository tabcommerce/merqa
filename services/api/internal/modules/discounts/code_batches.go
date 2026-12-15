package discounts

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/riverqueue"
	"time"
)

type BatchRequest struct {
	Total  int32  `json:"total" minimum:"1" maximum:"1000000"`
	Length int32  `json:"length" minimum:"4" maximum:"32"`
	Prefix string `json:"prefix,omitempty" maxLength:"32" pattern:"^[A-Za-z0-9_-]*$"`
}
type CodeBatch struct {
	BatchRequest
	ID         int64   `json:"id"`
	DiscountID int64   `json:"discount_id"`
	Generated  int32   `json:"generated"`
	Status     string  `json:"status" enum:"queued,running,completed,failed"`
	Failure    *string `json:"failure,omitempty"`
}
type issueCodesArgs struct {
	BatchID int64 `json:"batch_id"`
}

func (issueCodesArgs) Kind() string { return "discount_codes" }

func (s *Service) CreateCodeBatch(ctx context.Context, id int64, in BatchRequest) (CodeBatch, error) {
	var batch CodeBatch
	queue, err := riverqueue.New(s.deps.DB, &river.Config{})
	if err != nil {
		return batch, err
	}
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		raw, err := sqlc.New(tx).CreateCodeBatch(ctx, sqlc.CreateCodeBatchParams{RuleID: id, Total: in.Total, Prefix: in.Prefix, Length: in.Length})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRuleConflict
		}
		if err != nil {
			return err
		}
		if err = json.Unmarshal(raw, &batch); err != nil {
			return err
		}
		_, err = queue.InsertTx(ctx, tx, issueCodesArgs{batch.ID}, nil)
		return err
	})
	return batch, err
}

func (s *Service) ReadCodeBatch(ctx context.Context, rule, id int64) (CodeBatch, error) {
	var batch CodeBatch
	raw, err := sqlc.New(s.deps.DB).ReadCodeBatch(ctx, sqlc.ReadCodeBatchParams{ID: id, DiscountID: rule})
	if errors.Is(err, pgx.ErrNoRows) {
		return batch, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(raw, &batch)
	}
	return batch, err
}

type IssuedCode struct {
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
	ID         int64      `json:"id"`
	Code       string     `json:"code"`
}

func (s *Service) ListCodes(ctx context.Context, rule, after int64, limit int32) ([]IssuedCode, error) {
	rows, err := sqlc.New(s.deps.DB).ListIssuedCodes(ctx, sqlc.ListIssuedCodesParams{RuleID: rule, AfterID: after, PageSize: limit})
	codes := make([]IssuedCode, 0, len(rows))
	for _, row := range rows {
		var code IssuedCode
		if err := json.Unmarshal(row, &code); err != nil {
			return nil, err
		}
		codes = append(codes, code)
	}
	return codes, err
}

func (s *Service) ListCodeBatches(ctx context.Context, rule, after int64, limit int32) ([]CodeBatch, error) {
	rows, err := sqlc.New(s.deps.DB).ListCodeBatches(ctx, sqlc.ListCodeBatchesParams{RuleID: rule, AfterID: after, PageSize: limit})
	if err != nil {
		return nil, err
	}
	batches := make([]CodeBatch, len(rows))
	for i, raw := range rows {
		if err := json.Unmarshal(raw, &batches[i]); err != nil {
			return nil, err
		}
	}
	return batches, nil
}
