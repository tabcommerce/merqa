package reviews

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

// ReapBuyerDraft processes one expired/revoked root. Nothing here calls
// R2 or billing. CleanupOne owns object deletion and records confirmation;
// only then may a later reap forget those keys and remove the private root.
func (w MediaWorker) ReapBuyerDraft(ctx context.Context, store uuid.UUID) (bool, error) {
	if w.DB == nil || store == uuid.Nil {
		return false, errors.New("review draft sweep not configured")
	}
	found := false
	err := pgx.BeginFunc(ctx, w.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		root, err := q.LockDueBuyerDraft(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if err = q.ReleaseDueBuyerDraft(ctx, sqlc.ReleaseDueBuyerDraftParams{SourceID: root.SourceID, ID: root.ID}); err != nil {
			return err
		}
		if _, err = q.LockReviewMediaWorkerUsage(ctx); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		released, err := q.CancelDueDraftMedia(ctx, sqlc.CancelDueDraftMediaParams{SourceID: root.SourceID, ReviewID: root.ID})
		if err != nil {
			return err
		}
		if released > 0 {
			n, err := q.SettleReviewMediaUsage(ctx, -released)
			if err != nil {
				return err
			}
			if n != 1 {
				return errors.New("review draft has no media ledger")
			}
		}
		if err = q.PruneCleanDraftMedia(ctx, sqlc.PruneCleanDraftMediaParams{SourceID: root.SourceID, ReviewID: root.ID}); err != nil {
			return err
		}
		return q.PruneEmptyBuyerDraft(ctx, sqlc.PruneEmptyBuyerDraftParams{SourceID: root.SourceID, ID: root.ID})
	})
	return found && err == nil, err
}
