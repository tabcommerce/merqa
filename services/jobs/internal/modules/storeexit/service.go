// Package storeexit completes owner-requested store exits and archives.
package storeexit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/modules/storejobs"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

type Service struct {
	DB          *pgxpool.Pool
	RequireEdge bool
	Logger      *slog.Logger
	// Concurrency bounds the exits one sweep works on at once (default 8); StoreTimeout bounds
	// one exit's attempt (default 20 seconds).
	Concurrency  int
	StoreTimeout time.Duration
}

// errWaitingForEdge is the platform's own pending work, not the store's failure.
var errWaitingForEdge = errors.New("Waiting for cache purge acknowledgement.")

// Run completes the exit once outstanding cache withdrawal is acknowledged.
func (s *Service) Run(ctx context.Context, id uuid.UUID) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if _, err = q.LockExitingStore(ctx, id); errors.Is(err, pgx.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	current, err := q.PendingStoreExit(ctx)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && current.Phase == "disconnected") {
		return nil
	}
	if err != nil {
		return err
	}
	if s.RequireEdge && !current.EdgeReady {
		if err = q.RecordStoreExitError(ctx, errWaitingForEdge.Error()); err != nil {
			return err
		}
		if err = tx.Commit(ctx); err != nil {
			return err
		}
		return errWaitingForEdge
	}
	if err = q.CompleteStoreExit(ctx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// attempt runs one exit; a panic is this exit's failure, not the end of the process.
func (s *Service) attempt(ctx context.Context, id uuid.UUID) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("store exit panicked: %v", r)
		}
	}()
	return s.Run(ctx, id)
}

func (s *Service) Sweep(ctx context.Context) {
	ids, err := sqlc.New(s.DB).ListPendingStoreExits(ctx)
	if err != nil {
		s.Logger.Error("list store exits failed", "error", err)
		return
	}
	concurrency, timeout := s.Concurrency, s.StoreTimeout
	if concurrency < 1 {
		concurrency = 8
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	slots := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for _, id := range ids {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		wg.Add(1)
		go func(id uuid.UUID) {
			defer func() { <-slots; wg.Done() }()
			storeCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			err := s.attempt(storeCtx, id)
			if err != nil {
				s.Logger.Warn("store exit pending", "store_id", id, "error", err)
			}
			if ctx.Err() != nil {
				return // the sweep's own deadline is not this store's failure
			}
			s.record(ctx, id, err)
		}(id)
	}
	wg.Wait()
}

// record stores one store's exit attempt; each concurrent visit records its own outcome, as storejobs does.
func (s *Service) record(ctx context.Context, id uuid.UUID, err error) {
	if storejobs.DatabaseTimeout(s.Logger, id, "store_exit", err) {
		return
	}
	params := sqlc.RecordJobRunParams{Job: "store_exit", Ok: err == nil || errors.Is(err, errWaitingForEdge)}
	if err != nil {
		params.Error = pgtype.Text{String: err.Error(), Valid: true}
	}
	if _, recordErr := sqlc.New(s.DB).RecordJobRun(context.WithoutCancel(ctx), params); recordErr != nil {
		s.Logger.Error("recording store exit attempt failed", "store_id", id, "error", recordErr)
	}
}
