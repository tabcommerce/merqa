package reviews

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

var ErrMediaLease = errors.New("review media lease expired or replaced")

type MediaWorker struct {
	DB        *pgxpool.Pool
	Publisher MediaPublisher
	// Platform entitlement lookup; never take this limit from the job payload.
	Quota   func(context.Context, uuid.UUID) (int64, error)
	TxLimit func(context.Context, pgx.Tx, uuid.UUID) (int64, error)
	after   uuid.UUID
}

// ValidateDue processes one upload per due store before revisiting a busy tenant.
// The cursor is only a scheduling hint; PG owns leases and retry deadlines.
func (w *MediaWorker) ValidateDue(ctx context.Context, logger *slog.Logger) {
	stores, err := sqlc.New(w.DB).DueReviewValidationStores(ctx, w.after)
	if err != nil {
		logger.Error("listing due review validation failed", "error", err)
		return
	}
	for _, store := range stores {
		if ctx.Err() != nil {
			return
		}
		w.after = store
		if _, err := w.RunOne(ctx, store); err != nil {
			// Object and provider errors may include private URLs.
			logger.Warn("review media validation incomplete", "store", store)
		}
	}
	if len(stores) == 0 {
		w.after = uuid.Nil
	}
}

// RunOne claims at most one due upload for a verified store. Concurrent jobs
// may run for the same store. A process crash automatically releases the work
// after the PG lease; an ambiguous PUT is recorded before sending the bytes.
func (w MediaWorker) RunOne(ctx context.Context, store uuid.UUID) (bool, error) {
	if store == uuid.Nil || w.DB == nil || w.Quota == nil || w.TxLimit == nil {
		return false, errors.New("review media worker not configured")
	}
	q := sqlc.New(w.DB)
	token := uuid.New()
	j, err := q.ClaimReviewMedia(ctx, token)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	settle := func(outcome string, size, quota int64) error {
		post, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return w.settle(post, j, token, outcome, size, quota)
	}
	ioCtx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	_, err = q.LockReviewMediaWorkerAuthority(ioCtx, j.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, settle("canceled", 0, 0)
	}
	if err != nil {
		return true, err
	}
	r := model.MediaReservation{MediaScope: model.MediaScope{StoreID: store, SourceID: j.SourceID, ReviewID: j.ReviewID, UploadID: j.ID}, Size: j.BodyBytes, MIME: j.ContentType, SHA256: [32]byte(j.SourceSha256)}
	m, err := w.Publisher.publish(ioCtx, r, func(ctx context.Context, m model.ValidatedMedia) error {
		if j.ActualSha256 != nil && !bytes.Equal(j.ActualSha256, m.SHA256[:]) {
			return model.ErrInvalidMedia
		}
		n, err := q.RecordReviewMediaPutIntent(ctx, sqlc.RecordReviewMediaPutIntentParams{ID: j.ID, Size: m.Size, Digest: m.SHA256[:], Token: token})
		if err == nil && n == 0 {
			return ErrMediaLease
		}
		return err
	})
	if errors.Is(err, ErrMediaLease) {
		return true, err
	}
	if errors.Is(err, model.ErrInvalidMedia) {
		return true, settle("rejected", 0, 0)
	}
	var quota int64
	if err == nil {
		quota, err = w.Quota(ioCtx, store)
	}
	if err != nil {
		state := "queued"
		if j.Attempts >= 5 && ctx.Err() == nil {
			state = "canceled"
		}
		return true, errors.Join(err, settle(state, 0, 0))
	}
	return true, settle("ready", m.Size, quota)
}

func (w MediaWorker) settle(ctx context.Context, j sqlc.ClaimReviewMediaRow, token uuid.UUID, outcome string, size, quota int64) error {
	return pgx.BeginFunc(ctx, w.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		// Same order as API reservation: authority -> shared ledger -> upload.
		if outcome == "ready" {
			_, err := q.LockReviewMediaWorkerAuthority(ctx, j.ID)
			if errors.Is(err, pgx.ErrNoRows) {
				outcome = "canceled"
			} else if err != nil {
				return err
			}
		}
		used, err := q.LockReviewMediaWorkerUsage(ctx)
		if err != nil {
			return err
		}
		delta := -j.BodyBytes
		switch outcome {
		case "ready":
			active, err := q.ReviewMediaWorkerRetentionActive(ctx)
			if err != nil {
				return err
			}
			tier, err := w.TxLimit(ctx, tx, j.StoreID)
			if err != nil {
				return err
			}
			if !active || min(quota, tier) < 1 || size > min(quota, tier)-(used-j.BodyBytes) {
				outcome = "canceled"
			} else {
				delta = size - j.BodyBytes
			}
		case "queued":
			delta = 0
		}
		n, err := q.FinishReviewMediaLease(ctx, sqlc.FinishReviewMediaLeaseParams{ID: j.ID, Outcome: outcome, Token: token})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrMediaLease
		}
		if outcome == "ready" {
			// Parent already locked before the shared ledger. Invalidate any
			// moderation view that did not include this newly reviewable item.
			n, err = q.BumpReviewVersionForValidatedMedia(ctx, sqlc.BumpReviewVersionForValidatedMediaParams{SourceID: j.SourceID, ID: j.ReviewID})
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrMediaLease
			}
		}
		if delta != 0 {
			_, err = q.SettleReviewMediaUsage(ctx, delta)
		}
		return err
	})
}

// CleanupOne deletes only terminal upload-owned objects. The upload URL and
// any in-flight bounded PUT must expire before deletion. Recording a digest
// before PUT also covers crashes/ambiguous results. Ready retains its output.
func (w MediaWorker) CleanupOne(ctx context.Context, store uuid.UUID) (bool, error) {
	if store == uuid.Nil || w.DB == nil {
		return false, errors.New("review media worker not configured")
	}
	q := sqlc.New(w.DB)
	row, err := q.PickReviewMediaGarbage(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	r := model.MediaReservation{MediaScope: model.MediaScope{StoreID: store, SourceID: row.SourceID, ReviewID: row.ReviewID, UploadID: row.ID}, MIME: row.ContentType, Size: row.BodyBytes, SHA256: [32]byte(row.SourceSha256)}
	ioCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if row.State != "ready" && row.ActualSha256 != nil && !row.OutputCleaned {
		key, err := r.ValidatedKey([sha256.Size]byte(row.ActualSha256))
		if err != nil {
			return true, err
		}
		if err = w.Publisher.Private.Delete(ioCtx, key); err != nil {
			return true, err
		}
	}
	if !row.StagingCleaned {
		key, err := r.StagingKey()
		if err != nil {
			return true, err
		}
		if err = w.Publisher.Private.Delete(ioCtx, key); err != nil {
			return true, err
		}
	}
	_, err = q.AckReviewMediaGarbage(ctx, sqlc.AckReviewMediaGarbageParams{ID: row.ID, ExpectedState: row.State})
	return true, err
}

// ReapOne refunds one expired uncompleted upload without calling storage or
// billing. The terminal state makes the staging object eligible for CleanupOne.
func (w MediaWorker) ReapOne(ctx context.Context, store uuid.UUID) (bool, error) {
	if store == uuid.Nil || w.DB == nil {
		return false, errors.New("review media worker not configured")
	}
	var changed bool
	err := pgx.BeginFunc(ctx, w.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockReviewMediaWorkerUsage(ctx); errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		amount, err := q.ExpireOneReviewReservation(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = q.SettleReviewMediaUsage(ctx, -amount)
		changed = err == nil
		return err
	})
	return changed && err == nil, err
}
