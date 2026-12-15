package storeexit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

// Unlike a relational member, this ZIP is materialized only after the snapshot
// commits, from pinned live objects or an immutable offline copy.
const reviewName = "reviews.zip"
const reviewRelations = "commerce.review_records,commerce.review_moderation_receipts,commerce.review_media_uploads"

func reviewSources(ctx context.Context, q *sqlc.Queries, store uuid.UUID) (string, error) {
	h := sha256.New()
	var p uuid.UUID
	for {
		ids, err := q.ExitReviewSourcesPage(ctx, p)
		if err != nil {
			return "", err
		}
		if len(ids) == 0 {
			return hex.EncodeToString(h.Sum(nil)), nil
		}
		for _, id := range ids {
			h.Write(id[:])
		}
		p = ids[len(ids)-1]
	}
}

type privateReviewDir string

func (d privateReviewDir) Open(_ context.Context, key string) (io.ReadCloser, int64, error) {
	root, err := os.OpenRoot(string(d))
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	f, err := regularFile(root, key)
	if err != nil {
		return nil, 0, err
	}
	return f, -1, nil
}

// Compare only bounded streams of transaction-local metadata. The recovered
// media and the ZIP containing this metadata were verified outside the lock.
func reviewStageDigest(dir, name string) (string, error) {
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), errors.Join(err, f.Close())
}
