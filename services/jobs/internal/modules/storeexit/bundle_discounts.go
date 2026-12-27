package storeexit

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

func writeDiscountSection(ctx context.Context, q *sqlc.Queries, section string, w io.Writer) (int64, error) {
	return writeCommerceSections(w, []string{section}, func(section string, after json.RawMessage) ([]commerceRow, error) {
		rows, err := q.ExitDiscountsPage(ctx, sqlc.ExitDiscountsPageParams{Section: section, AfterKey: after})
		page := make([]commerceRow, len(rows))
		for i, r := range rows {
			page[i] = commerceRow{section, r.RowKey, r.Fact}
		}
		return page, err
	})
}
func writeDiscountDefinitions(ctx context.Context, q *sqlc.Queries, _ uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	return writeDiscountSection(ctx, q, "discounts", w)
}
func writeDiscountCodes(ctx context.Context, q *sqlc.Queries, _ uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	return writeDiscountSection(ctx, q, "discount_codes", w)
}

func restoreDiscountSection(ctx context.Context, q *exitrestore.Queries, section string, r io.Reader, n int64) error {
	return restoreRows(r, n, func(row commerceRow) bool {
		if row.Section != section {
			return false
		}
		if section == "discount_redemptions" {
			var claim struct {
				Subject        json.RawMessage `json:"subject_id"`
				IdentityReview *bool           `json:"identity_review"`
				QuotaReview    *bool           `json:"quota_review"`
			}
			if json.Unmarshal(row.Fact, &claim) != nil || claim.IdentityReview == nil || claim.QuotaReview == nil || len(claim.Subject) == 0 {
				return false
			}
			if string(claim.Subject) == "null" {
				return true
			}
			var id uuid.UUID
			return !*claim.IdentityReview && json.Unmarshal(claim.Subject, &id) == nil
		}
		if section != "discounts" {
			return true
		}
		var rule struct{ Definition json.RawMessage }
		if json.Unmarshal(row.Fact, &rule) != nil {
			return false
		}
		_, err := pricing.DecodeDefinition(rule.Definition)
		return err == nil
	}, func(batch []byte, count int) error {
		inserted, err := q.RestoreExitDiscounts(ctx, batch)
		if err == nil && inserted != int64(count) {
			return ErrInvalidBundle
		}
		return err
	})
}
func restoreDiscountDefinitions(ctx context.Context, q *exitrestore.Queries, _ uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreDiscountSection(ctx, q, "discounts", r, n)
}
func restoreDiscountCodes(ctx context.Context, q *exitrestore.Queries, _ uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreDiscountSection(ctx, q, "discount_codes", r, n)
}
