package storeexit

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
)

// InstallSavedObjects resolves keys from restored receipts, verifies the private
// generation, then writes the configured runtime backends outside a transaction.
func InstallSavedObjects(ctx context.Context, db *pgxpool.Pool, id uuid.UUID, report RestoreReport, live ThemeSource, review assetstore.R2) error {
	dir, err := os.MkdirTemp("", "restore-theme-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	q := sqlc.New(db)
	themes, err := stageExitThemes(ctx, q, id, dir)
	if err != nil {
		return err
	}
	if err = holdExitThemes(ctx, q, themes, 0); err != nil {
		return err
	}
	offline := offlineThemeSource(report.Objects)
	for _, hash := range themes.hashes() {
		b := themes.bodies[hash]
		if themes.primary {
			body, err := offline.Objects.ReadGeneration(ctx, b.ref)
			if err != nil {
				return err
			}
			if live.Objects == nil {
				return errors.New("missing live theme storage")
			}
			if err = live.Objects.Put(ctx, b.ref, body); err != nil {
				return err
			}
		} else if b.asset {
			if live.LegacyAssets == "" {
				return errors.New("missing theme assets directory")
			}
			body, err := os.ReadFile(filepath.Join(offline.LegacyAssets, hash))
			if err != nil {
				return err
			}
			if err = (assetstore.Dir{Root: live.LegacyAssets}).Put(b.ref.Hash, body); err != nil {
				return err
			}
		}
	}
	items, err := exitrestore.New(db).ArchiveReviewUploads(ctx)
	if err != nil {
		return err
	}
	for _, r := range items {
		if len(r.ActualSha256) != 32 || r.Bytes < 1 || r.Bytes > model.MediaByteLimit(r.ContentType) {
			return ErrInvalidBundle
		}
		sum := [32]byte(r.ActualSha256)
		scope := model.MediaScope{StoreID: id, SourceID: r.SourceID, ReviewID: r.ReviewID, UploadID: r.ID}
		dest, err := scope.ValidatedKey(sum)
		if err != nil {
			return err
		}
		scope.StoreID = report.Source
		if id != report.Source && scope.SourceID == id {
			scope.SourceID = report.Source
		}
		from, err := scope.ValidatedKey(sum)
		if err != nil {
			return err
		}
		f, _, err := privateReviewDir(report.Objects).Open(ctx, from)
		if err != nil {
			return err
		}
		body, err := io.ReadAll(io.LimitReader(f, r.Bytes+1))
		f.Close()
		if err != nil || int64(len(body)) != r.Bytes || sha256.Sum256(body) != sum {
			return ErrInvalidBundle
		}
		if err = review.Put(ctx, dest, body, r.ContentType); err != nil {
			return err
		}
	}
	return nil
}
