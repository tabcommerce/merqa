package themegc

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
)

func (s *Service) collectContent(ctx context.Context) error {
	// Skip ambiguous deletes for the rest of this run. Their retiring
	// generations remain retryable and cannot starve the following pages.
	failed := []uuid.UUID{}
	var failures error
	for ctx.Err() == nil {
		candidates, changed, err := s.claimContent(ctx, failed)
		if err != nil || (len(candidates) == 0 && !changed) {
			return errors.Join(failures, err)
		}
		var collected []uuid.UUID
		for _, row := range candidates {
			if ctx.Err() != nil {
				break
			}
			ref := assetstore.ThemeObjectRef{Kind: assetstore.ThemeObjectKind(row.Kind), Generation: row.ID, Hash: [sha256.Size]byte(row.Sha256), Size: row.Size}
			// Leave the rest of the run available if one backend call stalls.
			deletion, cancel := context.WithTimeout(ctx, 2*time.Second)
			err := s.ContentObjects.Delete(deletion, ref)
			cancel()
			if err != nil {
				failed = append(failed, row.ID)
				failures = errors.Join(failures, err)
			} else {
				collected = append(collected, row.ID)
			}
		}
		if len(collected) > 0 {
			if err := sqlc.New(s.DB).FinalizeThemeContentDeletion(ctx, collected); err != nil {
				return errors.Join(failures, err)
			}
		}
	}
	return errors.Join(failures, ctx.Err())
}

func (s *Service) claimContent(ctx context.Context, failed []uuid.UUID) ([]sqlc.ClaimThemeContentCandidatesRow, bool, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if err := q.LockThemeGC(ctx); err != nil {
		return nil, false, err
	}
	reset, err := q.ResetReferencedThemeContentCandidates(ctx, s.SnapshotsOnly)
	if err != nil {
		return nil, false, err
	}
	marked, err := q.MarkThemeContentCandidates(ctx, s.SnapshotsOnly)
	if err != nil {
		return nil, false, err
	}
	candidates, err := q.ClaimThemeContentCandidates(ctx, sqlc.ClaimThemeContentCandidatesParams{FailedIds: failed, SnapshotsOnly: s.SnapshotsOnly})
	if err != nil {
		return nil, false, err
	}
	return candidates, reset+marked > 0, tx.Commit(ctx)
}
