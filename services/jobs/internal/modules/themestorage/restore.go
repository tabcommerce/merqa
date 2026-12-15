package themestorage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/google/uuid"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
)

// RestoreLegacy reconstructs the legacy bodies before reopening legacy
// writers. All phases are resumable under the same frozen epoch. Across a
// failure the old source remains fenced and canonical bytes are retained.
func (m Migration) RestoreLegacy(ctx context.Context, epoch int64, limit int) (State, error) {
	state, err := m.State(ctx)
	if err != nil {
		return state, err
	}
	if state.Phase != "frozen_primary" || state.Epoch != epoch || m.Objects == nil || limit <= 0 || limit > MaxBatch {
		return state, errors.New("legacy restore requires the matching frozen primary epoch, an object backend and a valid batch size")
	}
	if err := m.restoreBodies(ctx, epoch, limit); err != nil {
		return state, err
	}
	if err := m.restoreStages(ctx, limit); err != nil {
		return state, err
	}
	if err := m.restoreOverlays(ctx, epoch, limit); err != nil {
		return state, err
	}
	r, err := sqlc.New(m.DB).ReturnThemeStorageToLegacy(ctx, epoch)
	return State{r.Phase, r.Epoch}, err
}

func (m Migration) restoreBodies(ctx context.Context, epoch int64, limit int) error {
	q := sqlc.New(m.DB)
	cursor := []byte{}
	for {
		rows, err := q.NextLegacyThemeContent(ctx, sqlc.NextLegacyThemeContentParams{AfterHash: cursor, BatchSize: int32(limit)})
		if err != nil {
			return err
		}
		batch := sqlc.RestoreLegacyThemeBodyBatchParams{}
		for _, row := range rows {
			cursor = row.Sha256
			if row.MaximumSize != row.Size || !row.ObjectID.Valid {
				return fmt.Errorf("cannot restore referenced theme hash %x", row.Sha256)
			}
			ref := contentRef(row)
			body, err := m.Objects.Read(ctx, ref)
			if err != nil {
				return fmt.Errorf("restore theme hash %s: %w", ref.SHA256(), err)
			}
			if row.PublicAsset {
				if m.AssetsDir == "" {
					return errors.New("ASSETS_DIR is required to restore public assets")
				}
				if err := (assetstore.Dir{Root: m.AssetsDir}).Put(ref.Hash, body); err != nil {
					return err
				}
			}
			if row.InlineBody {
				batch.Hashes = append(batch.Hashes, row.Sha256)
				batch.Bodies = append(batch.Bodies, body)
			}
		}
		if len(batch.Hashes) > 0 {
			if err := m.writeRestoreBatch(ctx, epoch, func(q *sqlc.Queries) error { return q.RestoreLegacyThemeBodyBatch(ctx, batch) }); err != nil {
				return err
			}
		}
		if len(rows) < limit {
			return nil
		}
	}
}

func (m Migration) restoreStages(ctx context.Context, limit int) error {
	q := sqlc.New(m.DB)
	cursor := sqlc.CanonicalThemeStagesParams{AfterHash: []byte{}, BatchSize: int32(limit)}
	for {
		rows, err := q.CanonicalThemeStages(ctx, cursor)
		if err != nil {
			return err
		}
		for _, row := range rows {
			cursor.AfterOperation, cursor.AfterHash = row.OperationID, row.Sha256
			if !row.ObjectID.Valid || m.AssetsDir == "" {
				return errors.New("canonical staged upload content or legacy staging directory is unavailable")
			}
			ref := assetstore.ThemeObjectRef{Kind: assetstore.ThemeFile, Hash: [32]byte(row.Sha256), Size: int64(row.Size), Generation: uuid.UUID(row.ObjectID.Bytes)}
			body, err := m.Objects.Read(ctx, ref)
			if err != nil {
				return fmt.Errorf("restore staged theme hash %s: %w", ref.SHA256(), err)
			}
			stage := assetstore.Dir{Root: filepath.Join(m.AssetsDir+".staging", row.StoreID.String(), row.OperationID.String()), Private: true}
			if err := stage.Put(ref.Hash, body); err != nil {
				return err
			}
		}
		if len(rows) < limit {
			return nil
		}
	}
}

func (m Migration) restoreOverlays(ctx context.Context, epoch int64, limit int) error {
	q := sqlc.New(m.DB)
	cursor := uuid.Nil
	for {
		rows, err := q.CanonicalPreviewOverlays(ctx, sqlc.CanonicalPreviewOverlaysParams{AfterID: cursor, BatchSize: int32(limit)})
		if err != nil {
			return err
		}
		batch := sqlc.RestoreLegacyPreviewOverlayBatchParams{}
		for _, row := range rows {
			cursor = row.ID
			ref := assetstore.ThemeObjectRef{Kind: assetstore.ThemeFile, Hash: [32]byte(row.Sha256), Size: row.Size, Generation: uuid.UUID(row.OverlayObjectID.Bytes)}
			body, err := m.Objects.Read(ctx, ref)
			if err != nil {
				return fmt.Errorf("restore preview overlay: %w", err)
			}
			batch.Bodies = append(batch.Bodies, string(body))
			batch.SessionIds = append(batch.SessionIds, row.ID)
			batch.ObjectIds = append(batch.ObjectIds, ref.Generation)
		}
		if len(batch.SessionIds) > 0 {
			if err := m.writeRestoreBatch(ctx, epoch, func(q *sqlc.Queries) error { return q.RestoreLegacyPreviewOverlayBatch(ctx, batch) }); err != nil {
				return err
			}
		}
		if len(rows) < limit {
			return nil
		}
	}
}

func (m Migration) writeRestoreBatch(ctx context.Context, epoch int64, apply func(*sqlc.Queries) error) error {
	tx, err := m.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if _, err := q.LockFrozenPrimaryEpoch(ctx, epoch); err != nil {
		return err
	}
	if err := q.EnableLegacyThemeRestore(ctx); err != nil {
		return err
	}
	if err := apply(q); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
