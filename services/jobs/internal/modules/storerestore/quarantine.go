// Package storerestore records offline restores and releases their outbound traffic.
package storerestore

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"tabcommerce.io/jobs/internal/modules/cdnpurge"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/storeidentity"
)

// Open releases the checked restore and commits the hosted store's durable
// River wake together with its invalidation. Retrying never queues a second wake.
func Open(ctx context.Context, db *pgxpool.Pool, id uuid.UUID, hosted bool) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := exitrestore.New(tx)
		actual, err := q.RestoreIdentityLocked(ctx)
		if err != nil {
			return err
		}
		if actual != id {
			return storeidentity.ErrIdentity
		}
		held, err := q.RestoreQuarantineLocked(ctx)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errors.New("no restored store to open")
			}
			return err
		}
		if !held {
			return nil
		}
		if err := q.ReleaseRestoreQuarantine(ctx); err != nil {
			return err
		}
		if !hosted {
			return nil
		}
		if err := q.EnqueueRestorePurge(ctx); err != nil {
			return err
		}
		queue, err := riverqueue.New(db, &river.Config{Schema: "public"})
		if err != nil {
			return err
		}
		if _, err = queue.InsertTx(ctx, tx, cdnpurge.Args{}, &river.InsertOpts{Queue: "periodic", MaxAttempts: 25}); err != nil {
			return err
		}
		return q.NotifyRestorePurge(ctx)
	})
}
