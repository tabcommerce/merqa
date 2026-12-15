package reviews

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	model "tabcommerce.io/domain/reviews"
)

// Reap refunds one bounded page of never-completed reservations, including
// expired ones, revoked installations and stores in media retention. Neither
// cleanup nor buyer data exit requires a live billing provider or a paid plan.
func (i MediaIssuer) Reap(ctx context.Context, store uuid.UUID) (int64, error) {
	tx, err := i.DB.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	q := sqlc.New(tx)
	if _, err = q.LockReviewMediaUsage(ctx); errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	active, err := q.ReviewMediaRetentionActive(ctx)
	if err != nil {
		return 0, err
	}
	released, err := q.ReleaseStaleReviewMediaUploads(ctx, sqlc.ReleaseStaleReviewMediaUploadsParams{NowAt: pgtype.Timestamptz{Time: i.now(), Valid: true}, RevokeAll: !active})
	if err != nil {
		return 0, err
	}
	if released > 0 {
		if err = q.AdjustReviewMediaUsage(ctx, -released); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	return released, nil
}

// PendingStageCleanup yields immutable, server-generated keys only after
// sigV4 expiry + clock skew allowance. Workers delete outside all database
// transactions and acknowledge on success (including an already-absent key).
func (i MediaIssuer) PendingStageCleanup(ctx context.Context, store uuid.UUID) ([]model.MediaReservation, error) {
	rows, err := sqlc.New(i.DB).PendingReviewStageCleanup(ctx, pgtype.Timestamptz{Time: i.now(), Valid: true})
	if err != nil {
		return nil, err
	}
	out := make([]model.MediaReservation, 0, len(rows))
	for _, r := range rows {
		u := model.MediaReservation{MediaScope: model.MediaScope{StoreID: r.StoreID, SourceID: r.SourceID, ReviewID: r.ReviewID, UploadID: r.ID}, Size: r.BodyBytes, MIME: r.ContentType}
		copy(u.SHA256[:], r.SourceSha256)
		out = append(out, u)
	}
	return out, nil
}

func (i MediaIssuer) AckStageCleanup(ctx context.Context, o model.MediaReservation) error {
	n, err := sqlc.New(i.DB).AckReviewStageCleanup(ctx, sqlc.AckReviewStageCleanupParams{SourceID: o.SourceID, ReviewID: o.ReviewID, ID: o.UploadID, NowAt: pgtype.Timestamptz{Time: i.now(), Valid: true}})
	if err == nil && n == 0 {
		return ErrMediaAuthority
	}
	return err
}
