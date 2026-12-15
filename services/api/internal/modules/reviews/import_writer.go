package reviews

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// HistoricalReview is an imported top-level review. The paired reader supplies no author identity.
type HistoricalReview struct {
	Body               string
	Rating             int16
	Approved, Verified bool
	CreatedAt          time.Time
}

// ImportHistoricalReview writes into the caller's page transaction without a moderation event or invitation.
func ImportHistoricalReview(ctx context.Context, tx pgx.Tx, store uuid.UUID, target, product int64, r HistoricalReview) (int64, error) {
	if store == uuid.Nil || target < 0 || product <= 0 || r.CreatedAt.IsZero() || r.Rating < 0 || r.Rating > 5 {
		return 0, errors.New("invalid historical review")
	}
	status := "unapproved"
	if r.Approved {
		status = "approved"
	}
	return sqlc.New(tx).ImportWooReview(ctx, sqlc.ImportWooReviewParams{SourceID: NativeScope(store).Source, TargetID: target, ProductID: product, Body: r.Body, Rating: r.Rating, Verified: r.Verified, Status: status, CreatedAt: r.CreatedAt})
}
