package discounts

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"strings"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/platformevents"
)

type CodeChange struct {
	Revision int32      `json:"revision"`
	Code     IssuedCode `json:"code"`
}

var ErrInvalidCode = errors.New("enter a non-empty code without surrounding spaces")

func (s *Service) changeCode(ctx context.Context, rule int64, revision int32, mutate func(*sqlc.Queries) ([]byte, error)) (CodeChange, error) {
	var change CodeChange
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		next, err := q.AdvanceCodeRuleRevision(ctx, sqlc.AdvanceCodeRuleRevisionParams{ID: rule, Revision: revision})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRuleConflict
		}
		if err != nil {
			return err
		}
		raw, err := mutate(q)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRuleConflict
		}
		var duplicate *pgconn.PgError
		if errors.As(err, &duplicate) && duplicate.Code == "23505" {
			return ErrCodeTaken
		}
		if err != nil {
			return err
		}
		change.Revision = next
		if err = json.Unmarshal(raw, &change.Code); err != nil {
			return err
		}
		return platformevents.Publish(ctx, tx, "discount.changed", 0, rule)
	})
	return change, err
}
func (s *Service) IssueCode(ctx context.Context, rule int64, revision int32, code string) (CodeChange, error) {
	if code == "" || strings.TrimSpace(code) != code {
		return CodeChange{}, ErrInvalidCode
	}
	return s.changeCode(ctx, rule, revision, func(q *sqlc.Queries) ([]byte, error) {
		return q.IssueDiscountCode(ctx, sqlc.IssueDiscountCodeParams{DiscountID: rule, Code: code})
	})
}
func (s *Service) RenameCode(ctx context.Context, rule, id int64, revision int32, code string) (CodeChange, error) {
	if code == "" || strings.TrimSpace(code) != code {
		return CodeChange{}, ErrInvalidCode
	}
	return s.changeCode(ctx, rule, revision, func(q *sqlc.Queries) ([]byte, error) {
		return q.RenameDiscountCode(ctx, sqlc.RenameDiscountCodeParams{RuleID: rule, ID: id, Code: code})
	})
}
func (s *Service) ArchiveCode(ctx context.Context, rule, id int64, revision int32) (CodeChange, error) {
	return s.changeCode(ctx, rule, revision, func(q *sqlc.Queries) ([]byte, error) {
		return q.ArchiveDiscountCode(ctx, sqlc.ArchiveDiscountCodeParams{DiscountID: rule, ID: id})
	})
}
