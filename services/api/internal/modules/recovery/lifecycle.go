package recovery

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var errUnavailable = errors.New("recovery unavailable")

type generationRef struct{ store, source, id uuid.UUID }

// Keep capability checks and updates in one short PG transaction. Read the
// clock after acquiring the lock so waiting cannot prolong a token's life.
func (l lifecycle) locked(ctx context.Context, ref generationRef, apply func(*sqlc.Queries, sqlc.LockRecoveryCapabilityRow, time.Time) error) error {
	return pgx.BeginFunc(ctx, l.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, err := q.LockRecoveryCapability(ctx, sqlc.LockRecoveryCapabilityParams{SourceID: ref.source, ID: ref.id})
		if errors.Is(err, pgx.ErrNoRows) {
			return errUnavailable
		}
		if err != nil {
			return err
		}
		now := l.now()
		if !now.Before(row.ExpiresAt) {
			return errUnavailable
		}
		return apply(q, row, now)
	})
}

func deadline(until, expires time.Time) pgtype.Timestamptz {
	if expires.Before(until) {
		until = expires
	}
	return pgtype.Timestamptz{Time: until, Valid: true}
}

// Private persistence primitives only: neither issue nor claim is a safe
// entry point for a handler until the live suppression/cart guards exist.
func (l lifecycle) issue(ctx context.Context, ref generationRef, version int64) ([32]byte, error) {
	var token [32]byte
	_, _ = rand.Read(token[:])
	digest := sha256.Sum256(token[:])
	err := l.locked(ctx, ref, func(q *sqlc.Queries, row sqlc.LockRecoveryCapabilityRow, now time.Time) error {
		if row.Suppressed || row.State != "abandoned" || row.Version != version {
			return errUnavailable
		}
		return q.WriteRecoveryCapability(ctx, sqlc.WriteRecoveryCapabilityParams{SourceID: ref.source, ID: ref.id, TokenHash: digest[:], TokenUntil: deadline(now.Add(72*time.Hour), row.ExpiresAt)})
	})
	if err != nil {
		return [32]byte{}, err
	}
	return token, nil
}

func (l lifecycle) revoke(ctx context.Context, ref generationRef, version int64) error {
	return l.locked(ctx, ref, func(q *sqlc.Queries, row sqlc.LockRecoveryCapabilityRow, _ time.Time) error {
		if row.State != "abandoned" || row.Version != version {
			return errUnavailable
		}
		return q.WriteRecoveryCapability(ctx, sqlc.WriteRecoveryCapabilityParams{SourceID: ref.source, ID: ref.id})
	})
}

func (l lifecycle) claim(ctx context.Context, ref generationRef, token [32]byte) (uuid.UUID, error) {
	digest := sha256.Sum256(token[:])
	attempt := uuid.New()
	err := l.locked(ctx, ref, func(q *sqlc.Queries, row sqlc.LockRecoveryCapabilityRow, now time.Time) error {
		if row.Suppressed || row.State != "abandoned" || !row.TokenUntil.Valid || !now.Before(row.TokenUntil.Time) || subtle.ConstantTimeCompare(digest[:], row.TokenHash) != 1 {
			return errUnavailable
		}
		return q.ClaimRecoveryAttempt(ctx, sqlc.ClaimRecoveryAttemptParams{SourceID: ref.source, ID: ref.id, AttemptID: pgtype.UUID{Bytes: attempt, Valid: true}, LeaseUntil: deadline(now.Add(90*time.Second), row.ExpiresAt)})
	})
	if err != nil {
		return uuid.Nil, err
	}
	return attempt, nil
}

// Only a definitive rollback of this exact attempt can enable a fresh link.
// A timeout or an expired lease is not a definitive cart outcome.
func (l lifecycle) confirmRollback(ctx context.Context, ref generationRef, attempt uuid.UUID) error {
	return l.locked(ctx, ref, func(q *sqlc.Queries, row sqlc.LockRecoveryCapabilityRow, _ time.Time) error {
		if (row.State != "restoring" && row.State != "interrupted") || !row.AttemptID.Valid || row.AttemptID.Bytes != attempt {
			return errUnavailable
		}
		return q.CloseRecoveryCapture(ctx, sqlc.CloseRecoveryCaptureParams{SourceID: ref.source, ID: ref.id, State: "abandoned"})
	})
}

// One bounded pass for one tenant; no external I/O and no global queue lock.
func (l lifecycle) sweep(ctx context.Context, store uuid.UUID) error {
	q, now := sqlc.New(l.db), l.now()
	if err := q.ConvertOrderedRecoveries(ctx); err != nil {
		return err
	}
	if err := q.AdvanceDueRecoveries(ctx, sqlc.AdvanceDueRecoveriesParams{AsOf: now, AbandonBefore: now.Add(-time.Hour)}); err != nil {
		return err
	}
	if err := q.PurgeExpiredRecoveries(ctx, now); err != nil {
		return err
	}
	return q.PurgeExpiredRecoverySessions(ctx, now.Add(-retention))
}
