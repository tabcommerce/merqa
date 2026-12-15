package imports

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/storeidentity"
)

func (s *Service) startWriteTx(ctx context.Context, a audit.Actor, row sqlc.MigratorRun, session Session) (Session, error) {
	var saved sqlc.MigratorRun
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		saved, err = saveSessionTx(ctx, tx, a, row, session, "import_session.write_started")
		if err != nil {
			return err
		}
		return s.queuePage(ctx, tx, a, session, saved.Revision)
	})
	if err != nil {
		return Session{}, err
	}
	return exposeSession(saved)
}

func (s *Service) queuePage(ctx context.Context, tx pgx.Tx, a audit.Actor, session Session, revision int64) error {
	queue, err := riverqueue.New(s.db, &river.Config{})
	if err != nil {
		return err
	}
	_, err = queue.InsertTx(ctx, tx, riverqueue.WooImportPage{Store: a.StoreID, Session: session.ID, Job: session.Job.ID, Revision: revision}, &river.InsertOpts{Queue: "woo_import", MaxAttempts: 5})
	return err
}

// RunPage is called by the durable worker. The revision is consumed exactly once, including
// source retries. Obsolete deliveries after an admin command or shutdown need no work.
func (s *Service) RunPage(ctx context.Context, args riverqueue.WooImportPage) error {
	store, err := storeidentity.Load(ctx, s.db, args.Store.String())
	if err != nil {
		return err
	}
	_, err = s.AdvanceJob(ctx, audit.Actor{StoreID: store}, args.Session, args.Job, args.Revision)
	if errors.Is(err, ErrSessionConflict) || errors.Is(err, ErrSessionMissing) || errors.Is(err, ErrJobState) || errors.Is(err, ErrSessionExpired) {
		return nil
	}
	return err
}

func (s *Service) saveWriteRetry(ctx context.Context, a audit.Actor, row sqlc.MigratorRun, session Session) (Session, error) {
	var saved sqlc.MigratorRun
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		saved, err = saveSessionTx(ctx, tx, a, row, session, "")
		if err != nil {
			return err
		}
		if session.Job.State == JobFailed {
			// A failed run keeps the products its earlier pages wrote.
			return recomputeImported(ctx, tx, a.StoreID, row.ID)
		}
		if session.Job.State != JobRunning {
			return nil
		}
		return s.queuePage(ctx, tx, a, session, saved.Revision)
	})
	if err != nil {
		return Session{}, err
	}
	return exposeSession(saved)
}
