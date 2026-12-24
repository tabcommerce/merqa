package dataretention

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

// Erasures carries out owners' durable erasure requests. Every step commits
// the rows it erased together with the cursor that passed them, so a restart
// continues from the last commit. A request is completed only after the
// private objects that held a copy are confirmed deleted.
type Erasures struct {
	DB *pgxpool.Pool
	// CustomDataUsage releases logical quota in the same transaction as the erasure.
	// It is nil in an edition whose Custom Data writes are not metered.
	CustomDataUsage func(context.Context, pgx.Tx, int64, int64) error
	Logger          *slog.Logger
}

const (
	erasureLease = 2 * time.Minute
	// One request works this long before the next one of any store gets its turn.
	erasureSlice = 20 * time.Second
	// How often a request that only waits for object deletion is looked at again.
	erasureWait = time.Minute
)

type erasureStep int

const (
	erasureAdvanced erasureStep = iota
	erasureWaiting
	erasureDone
	erasureLost
)

// Run works on every due request in turn until none is due.
func (s *Erasures) Run(ctx context.Context) {
	for ctx.Err() == nil {
		claimed, err := s.RunOne(ctx)
		if err != nil {
			s.Logger.Error("privacy erasure incomplete", "error", err)
		}
		if !claimed {
			return
		}
	}
}

// RunOne claims the longest-waiting due request and advances it for one
// slice. It reports whether a request was claimed. A failed step leaves the
// committed progress in place and backs the request off; it is never given up.
func (s *Erasures) RunOne(ctx context.Context) (bool, error) {
	if s.DB == nil {
		return false, errors.New("privacy erasures not configured")
	}
	q := sqlc.New(s.DB)
	token := uuid.New()
	job, err := q.ClaimPrivacyErasure(ctx, sqlc.ClaimPrivacyErasureParams{Token: token, LeaseSeconds: int32(erasureLease / time.Second)})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	release := sqlc.ReleasePrivacyErasureParams{ID: job.ID, Token: token}
	for deadline := time.Now().Add(erasureSlice); ; {
		step, err := s.attempt(ctx, job.StoreID, job.ID, token)
		if err != nil {
			if ctx.Err() == nil { // Shutdown is not the request's failure.
				release.Failed, release.RetrySeconds = true, 30<<min(job.Attempts, 7)
				err = fmt.Errorf("store %s erasure %s: %w", job.StoreID, job.ID, err)
			}
			return true, errors.Join(err, s.release(ctx, q, release))
		}
		switch step {
		case erasureDone, erasureLost:
			return true, nil
		case erasureWaiting:
			release.RetrySeconds = int32(erasureWait / time.Second)
			return true, s.release(ctx, q, release)
		}
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			return true, s.release(ctx, q, release)
		}
	}
}

func (s *Erasures) release(ctx context.Context, q *sqlc.Queries, p sqlc.ReleasePrivacyErasureParams) error {
	post, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return q.ReleasePrivacyErasure(post, p)
}

// attempt contains a panic to its own request, which then backs off like any failed step.
func (s *Erasures) attempt(ctx context.Context, store, id, token uuid.UUID) (step erasureStep, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("privacy erasure step panicked: %v", r)
		}
	}()
	return s.step(ctx, store, id, token)
}

// step is one transaction: it takes the request under its lease, erases one
// window or confirms the purge, and commits the cursor with it.
func (s *Erasures) step(ctx context.Context, store, id, token uuid.UUID) (erasureStep, error) {
	result := erasureAdvanced
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		e, err := q.LockPrivacyErasure(ctx, sqlc.LockPrivacyErasureParams{ID: id, Token: token})
		if errors.Is(err, pgx.ErrNoRows) {
			result = erasureLost
			return nil
		}
		if err != nil {
			return err
		}
		subject := PrivacySubject{Email: e.Email, Customer: e.CustomerID}
		if e.CustomerSourceID.Valid {
			subject.Source = e.CustomerSourceID.Bytes
		}
		next := sqlc.AdvancePrivacyErasureParams{State: e.State, ReviewSource: e.ReviewSource, ReviewAfter: e.ReviewAfter, LeaseSeconds: int32(erasureLease / time.Second), ID: id, Token: token}
		switch e.State {
		case "pending":
			// The request itself withdraws every archive generated before it.
			if err = q.RevokeExitArchives(ctx); err != nil {
				return err
			}
			next.State = "reviews"
		case "reviews":
			if err = eraseReviews(ctx, q, store, subject, &next); err != nil {
				return err
			}
		case "accounts":
			if err = s.eraseAccounts(ctx, tx, q, store, subject, &next); err != nil {
				return err
			}
		case "purging":
			n, err := q.CompletePrivacyErasure(ctx, sqlc.CompletePrivacyErasureParams{ID: id, Token: token})
			if result = erasureWaiting; n == 1 {
				result = erasureDone
			}
			return err
		default:
			return fmt.Errorf("privacy erasure in state %q under a lease", e.State)
		}
		return q.AdvancePrivacyErasure(ctx, next)
	})
	return result, err
}

// eraseReviews blanks the subject's reviews in one window.
func eraseReviews(ctx context.Context, q *sqlc.Queries, store uuid.UUID, subject PrivacySubject, next *sqlc.AdvancePrivacyErasureParams) error {
	email, scanned := privacyEmail(subject.Email), int32(0)
	if email != "" { // Reviews carry no customer ID; a customer-only subject has none to match.
		window, err := q.ErasePrivacyReviewWindow(ctx, sqlc.ErasePrivacyReviewWindowParams{Email: email, AfterSource: next.ReviewSource, AfterID: next.ReviewAfter})
		if err != nil {
			return err
		}
		if window.Erased > 0 {
			if err = q.RevokeExitArchives(ctx); err != nil {
				return err
			}
		}
		scanned, next.ReviewSource, next.ReviewAfter = window.Scanned, window.LastSource, window.LastID
	}
	if scanned == 0 {
		next.State = "accounts"
	}
	return nil
}

// How many checkout recoveries one transaction deletes.
const erasureRecoveryWindow = 256

// eraseAccounts deletes the subject's customer account, metafields, and one
// window of their checkout recoveries. The account and customer fields use store identity
// and customer ID. Guest order fields and recoveries match the exact normalized email.
// It is the last scan: its final transaction takes the store's archive slot
// whether or not anything matched, so every archive volume that could hold an
// erased row was recorded before the scanned_at this transaction stamps.
func (s *Erasures) eraseAccounts(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, store uuid.UUID, subject PrivacySubject, next *sqlc.AdvancePrivacyErasureParams) error {
	if err := q.EraseDownloadNetworkDetails(ctx, sqlc.EraseDownloadNetworkDetailsParams{Customer: subject.Customer, Source: subject.Source, Email: privacyEmail(subject.Email)}); err != nil {
		return err
	}
	if subject.Customer > 0 && subject.Source != uuid.Nil {
		deleted, err := q.ErasePrivacyCustomerMetafields(ctx, sqlc.ErasePrivacyCustomerMetafieldsParams{SourceID: subject.Source, CustomerID: subject.Customer})
		if err != nil {
			return err
		}
		if deleted != nil && s.CustomDataUsage != nil {
			// Customer metafields are scalar strings. Use the same compact Go
			// JSON encoding as the writer, not jsonb display text or disk size.
			var values map[string]map[string]string
			if err := json.Unmarshal(deleted, &values); err != nil {
				return err
			}
			logical, err := json.Marshal(values)
			if err != nil {
				return err
			}
			if err := s.CustomDataUsage(ctx, tx, -1, -int64(len(logical))); err != nil {
				return err
			}
		}
		if err := q.ErasePrivacyOrderMetafields(ctx, sqlc.ErasePrivacyOrderMetafieldsParams{SourceID: subject.Source, CustomerID: subject.Customer}); err != nil {
			return err
		}
		if _, err := q.ErasePrivacyAccount(ctx, sqlc.ErasePrivacyAccountParams{SourceID: subject.Source, CustomerID: subject.Customer}); err != nil {
			return err
		}
	}
	if email := privacyEmail(subject.Email); email != "" {
		if err := q.ErasePrivacyGuestOrderMetafields(ctx, sqlc.ErasePrivacyGuestOrderMetafieldsParams{RequestID: next.ID, Token: next.Token}); err != nil {
			return err
		}
		considered, err := q.ErasePrivacyRecoveryWindow(ctx, sqlc.ErasePrivacyRecoveryWindowParams{Email: email, PageSize: erasureRecoveryWindow})
		if err != nil {
			return err
		}
		if considered < erasureRecoveryWindow {
			next.State = "purging"
		}
	} else {
		next.State = "purging"
	}
	return q.RevokeExitArchives(ctx)
}
