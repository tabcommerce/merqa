// Package themepublish executes reviewed platform theme schedules atomically.
package themepublish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"sync"
	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"time"
)

type Service struct {
	DB         *pgxpool.Pool
	Now        func() time.Time
	Capability func(context.Context, uuid.UUID) error
	// Entitled answers whether the store's plan still includes scheduled publication, read in the
	// publishing transaction (the cloud edition's entitlement observation); nil: every store is.
	Entitled func(context.Context, sqlc.DBTX, uuid.UUID) (bool, error)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}
func (s *Service) Run(ctx context.Context) error {
	rows, e := sqlc.New(s.DB).DueThemeSchedules(ctx, pgtype.Timestamptz{Time: s.now(), Valid: true})
	if e != nil {
		return e
	}
	slots := make(chan struct{}, 4)
	errs := make(chan error, len(rows))
	var wg sync.WaitGroup
	for _, row := range rows {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return ctx.Err()
		}
		wg.Add(1)
		go func(row sqlc.DueThemeSchedulesRow) {
			defer wg.Done()
			defer func() { <-slots }()
			// A panic is this schedule's failure, not the end of the process.
			defer func() {
				if r := recover(); r != nil {
					errs <- fmt.Errorf("scheduled publication panicked: %v", r)
				}
			}()
			if e := s.RunOne(ctx, row.StoreID, row.ID); e != nil {
				errs <- e
			}
		}(row)
	}
	wg.Wait()
	close(errs)
	var all []error
	for e := range errs {
		all = append(all, e)
	}
	return errors.Join(all...)
}
func pointer(id pgtype.UUID) *uuid.UUID {
	if !id.Valid {
		return nil
	}
	v := uuid.UUID(id.Bytes)
	return &v
}
func (s *Service) RunOne(ctx context.Context, store, operation uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	q := sqlc.New(s.DB)
	row, e := q.GetThemeSchedule(ctx, operation)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	now := s.now()
	if row.State != "pending" || row.RunAt.After(now) {
		return nil
	}
	var capabilityErr error
	if row.RequiresCustomData && s.Capability != nil && now.Before(row.RunAt.Add(24*time.Hour)) {
		check, done := context.WithTimeout(ctx, 5*time.Second)
		capabilityErr = s.Capability(check, store)
		done()
	}
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q = sqlc.New(tx)
	phase, e := q.LockPublicationStore(ctx)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	if e = q.LockPublicationBodies(ctx); e != nil {
		return e
	}
	row, e = q.GetThemeSchedule(ctx, operation)
	if e != nil {
		return e
	}
	if row.State != "pending" || row.RunAt.After(now) {
		return nil
	}
	finish := func(state, reason string) error {
		if e := q.SetThemeScheduleOutcome(ctx, sqlc.SetThemeScheduleOutcomeParams{ID: operation, State: state, LastError: reason}); e != nil {
			return e
		}
		return tx.Commit(ctx)
	}
	if phase != "connected" {
		return finish("cancelled", "store_exited")
	}
	if s.Entitled != nil {
		entitled, e := s.Entitled(ctx, tx, store)
		if e != nil {
			return e
		}
		if !entitled {
			return finish("cancelled", "feature_required")
		}
	}
	if !now.Before(row.RunAt.Add(24 * time.Hour)) {
		return finish("failed", "execution_window_expired")
	}
	var req themedev.PublicationRequest
	if json.Unmarshal(row.Request, &req) != nil || req.OperationID != operation || req.RevisionID != row.RevisionID {
		return finish("failed", "invalid_intent")
	}
	review, e := q.ScheduledPublicationReview(ctx, row.ThemeID)
	if errors.Is(e, pgx.ErrNoRows) {
		return finish("failed", "review_changed")
	}
	if e != nil {
		return e
	}
	var source *uuid.UUID
	if review.SourceRevisionID != uuid.Nil {
		source = &review.SourceRevisionID
	}
	snapshot := themedev.PublicationState{Candidate: uuid.UUID(review.CandidateID.Bytes), Current: review.CandidateID.Valid && review.Version == row.ThemeVersion, MainTheme: pointer(review.MainThemeID), MainRevision: pointer(review.MainRevisionID), SourceRevision: source, SourceDrift: review.SourceDrift}
	if themedev.ValidatePublication(snapshot, req) != nil {
		return finish("failed", "review_changed")
	}
	if capabilityErr != nil {
		return finish("pending", "capability_unavailable")
	}
	if e = q.UnpublishScheduledMain(ctx, row.ThemeID); e != nil {
		return e
	}
	if e = q.PublishScheduledTheme(ctx, row.ThemeID); e != nil {
		return e
	}
	if e = q.PinScheduledPublication(ctx, row.RevisionID); e != nil {
		return e
	}
	previous := pgtype.UUID{}
	if req.ExpectedMainRevisionID != nil {
		previous = pgtype.UUID{Bytes: *req.ExpectedMainRevisionID, Valid: true}
	}
	if e = q.CreateScheduledPublicationReceipt(ctx, sqlc.CreateScheduledPublicationReceiptParams{ID: operation, ThemeID: row.ThemeID, RevisionID: row.RevisionID, PreviousRevisionID: previous, ThemeVersion: row.ThemeVersion, RequestHash: themedev.PublicationHash(row.ThemeID, req)}); e != nil {
		return e
	}
	if e = q.EnqueueScheduledThemeSnapshot(ctx, row.ThemeID); e != nil {
		return e
	}
	payload, _ := json.Marshal(map[string]any{"store_id": store, "theme_id": row.ThemeID, "version": row.ThemeVersion})
	if e = q.NotifyScheduledTheme(ctx, string(payload)); e != nil {
		return e
	}
	return finish("committed", "")
}
