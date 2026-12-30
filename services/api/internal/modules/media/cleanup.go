package media

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/storeidentity"
	"tabcommerce.io/platform/wake"
)

// A merchant bucket is identified by its persisted settings revision.
// The default writer has no revision so also bind its deployment location.
func (l *Library) backend(target *assetstore.MerchantS3) string {
	if target != nil {
		return "s3"
	}
	if l.Objects != nil {
		return fmt.Sprintf("r2:%x", sha256.Sum256([]byte(l.Objects.Endpoint+"\x00"+l.Objects.Bucket)))
	}
	root, _ := filepath.Abs(l.Root)
	return fmt.Sprintf("local:%x", sha256.Sum256([]byte(root)))
}

func (l *Library) reserve(ctx context.Context, q *sqlc.Queries, key string, revision uuid.UUID, target *assetstore.MerchantS3, generation uuid.UUID, op string) error {
	n, err := q.ReserveMediaOperation(ctx, sqlc.ReserveMediaOperationParams{StorageKey: key, StorageRevision: revision, Backend: l.backend(target), Generation: generation, Operation: op})
	if err == nil && n != 1 {
		return &adminerr.ConflictError{}
	}
	return err
}
func finishOperation(ctx context.Context, q *sqlc.Queries, generation, lease uuid.UUID) error {
	n, err := q.FinishMediaOperation(ctx, sqlc.FinishMediaOperationParams{Generation: generation, Lease: lease})
	if err == nil && n != 1 {
		return &adminerr.ConflictError{}
	}
	return err
}

var errCleanupStorageChanged = errors.New("media cleanup storage changed")

func (l *Library) cleanupStorage(ctx context.Context, store, revision uuid.UUID, backend string) (*assetstore.MerchantS3, error) {
	target, current, err := (Storage{DB: l.DB, Identity: store}).Resolve(ctx, l.Key)
	if err != nil {
		return nil, err
	}
	if current != revision || l.backend(target) != backend {
		return nil, errCleanupStorageChanged
	}
	return target, nil
}

// VerifyCleanupStorage refuses a manual retry against a different backend.
// The worker independently verifies the binding again after it takes a lease.
func (l *Library) VerifyCleanupStorage(ctx context.Context, store, revision uuid.UUID, backend string) error {
	if _, err := l.cleanupStorage(ctx, store, revision, backend); err != nil {
		return &adminerr.Error{Status: 409, Code: "media_storage_unverified", Message: "Verify the original storage before retrying cleanup."}
	}
	return nil
}

// Only the holder of the current lease may retire this generation. No
// database transaction or process mutex is held across remote I/O.
func (l *Library) cleanup(ctx context.Context, store, generation uuid.UUID, manual bool) error {
	q := sqlc.New(l.DB)
	lease := uuid.New()
	r, err := q.ClaimMediaCleanup(ctx, sqlc.ClaimMediaCleanupParams{Lease: lease, Generation: generation, Manual: manual})
	if errors.Is(err, pgx.ErrNoRows) {
		pending, e := q.PendingMediaCleanup(ctx, generation)
		if e == nil && manual && pending {
			return &adminerr.ConflictError{}
		}
		return e
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	target, err := l.cleanupStorage(ctx, store, r.StorageRevision, r.Backend)
	if err == nil {
		err = l.unlinkUnused(ctx, store, r.StorageKey, target)
	}
	if err != nil {
		recovery, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		if errors.Is(err, errCleanupStorageChanged) || r.Attempts >= 10 {
			reason := "retry_exhausted"
			if errors.Is(err, errCleanupStorageChanged) {
				reason = "storage_changed"
			}
			n, e := q.RequireMediaCleanupReview(recovery, sqlc.RequireMediaCleanupReviewParams{Reason: reason, Generation: generation, Lease: lease})
			if e != nil || n != 1 {
				return errors.Join(err, e)
			}
			return &adminerr.Error{Status: 409, Code: "media_cleanup_review", Message: "Media cleanup requires review in storage settings."}
		}
		return errors.Join(err, q.FailMediaCleanup(recovery, sqlc.FailMediaCleanupParams{Generation: generation, Lease: lease}))
	}
	return finishOperation(ctx, q, generation, lease)
}

func (l *Library) recoverOperations(ctx context.Context) error {
	generations, err := sqlc.New(l.DB).NextMediaCleanup(ctx)
	if err != nil || len(generations) == 0 {
		return err
	}
	store, err := storeidentity.Load(ctx, l.DB, "")
	if err != nil {
		return err
	}
	var failures error
	for _, id := range generations {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		failures = errors.Join(failures, l.cleanup(ctx, store, id, false))
	}
	return failures
}

// RegisterCleanup runs only in the writer process, with its volume and storage
// credentials. A failed unlink has already scheduled a retry or owner review.
// Reread the durable deadline even when one object in a batch failed.
func (l *Library) RegisterCleanup(timer *wake.Scheduler, logger *slog.Logger) error {
	q := sqlc.New(l.DB)
	return timer.Register("library_cleanup", func(ctx context.Context) (time.Time, error) {
		at, err := wake.DueTime(q.NextMediaCleanupDeadline(ctx))
		if err != nil || at.IsZero() || at.After(time.Now()) {
			return at, err
		}
		if err := l.recoverOperations(ctx); err != nil && ctx.Err() == nil {
			logger.WarnContext(ctx, "Media cleanup incomplete, check storage settings")
		}
		next, err := wake.DueTime(q.NextMediaCleanupDeadline(ctx))
		if err == nil && next.Equal(at) {
			// The claim may have failed before recording a retry.
			return time.Now().Add(time.Second), nil
		}
		return next, err
	})
}
