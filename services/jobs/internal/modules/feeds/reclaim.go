package feeds

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/jobs/internal/modules/storejobs"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

// Match the two object ID partitions in ListFeedReclaims.
func feedSlot(object uuid.UUID) int32 { return int32(object[0] % 2) }

// The checked-out session owns only this visit's advisory locks. Always clear them before
// returning it to the shared pool, including locks whose query response was lost.
func (s *Service) withSession(ctx context.Context, work func(*sqlc.Queries) error) error {
	conn, err := s.DB.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	q := sqlc.New(conn)
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := q.ClearFeedSessionLocks(cleanup); err != nil {
			conn.Conn().Close(cleanup)
		}
	}()
	return work(q)
}

// ponytail: two slow sources can each hold a slot until their store visit expires. Other
// stores skip busy slots and rotate least-recently-visited first, so refreshes can slow.
// ListDueFeedConnections cools down failed visits from their completion.
func withCopySlot(ctx context.Context, q *sqlc.Queries, work func() error) error {
	slot, err := q.TryLockFeedSlot(ctx)
	if err != nil {
		return err
	}
	if slot < 0 {
		return &storejobs.Skipped{Reason: "feed copy slots busy"}
	}
	err = work()
	return errors.Join(err, q.UnlockFeedSlot(ctx, slot))
}

// File locks survive the loss of a database session while its download or PUT is still
// running. The two empty lock files have stable names and stay on the staging filesystem.
func claimStagingSlot(dir string) (*os.File, error) {
	lockDir := filepath.Join(dir, ".projectw-feed-locks")
	if err := os.Mkdir(lockDir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("%w: %w", errStaging, err)
	}
	info, err := os.Lstat(lockDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errStaging, err)
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, fmt.Errorf("%w: copy locks require a private directory owned by Jobs", errStaging)
	}
	for _, name := range []string{"0", "1"} {
		file, err := os.OpenFile(filepath.Join(lockDir, name), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errStaging, err)
		}
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return file, nil
		}
		file.Close()
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w: %w", errStaging, err)
		}
	}
	return nil, &storejobs.Skipped{Reason: "feed staging slots busy"}
}

type reclaimRound struct {
	processed, succeeded, deferred, deleteAttempts int
	deleteTime                                     time.Duration
}

func (s *Service) reclaim(ctx context.Context) error {
	var result error
	for slot := int32(0); slot < 2; slot++ {
		visit, cancel := context.WithTimeout(ctx, 10*time.Second)
		var round reclaimRound
		err := s.withSession(visit, func(q *sqlc.Queries) error { return s.reclaimSlot(visit, q, slot, &round) })
		cancel()
		s.log().Info("feed reclaim round", "lane", slot, "processed", round.processed, "succeeded", round.succeeded,
			"deferred", round.deferred, "failed", round.processed-round.succeeded-round.deferred, "delete_attempts", round.deleteAttempts,
			"delete_total_us", round.deleteTime.Microseconds(), "error", err)
		result = errors.Join(result, err)
	}
	return result
}

func (s *Service) reclaimSlot(ctx context.Context, q *sqlc.Queries, slot int32, round *reclaimRound) error {
	rows, err := q.ListFeedReclaims(ctx, slot)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	objects := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		objects[i] = row.ObjectID
	}
	held, err := q.LockAvailableFeedObjects(ctx, objects)
	if err != nil {
		return err
	}
	locked := make(map[uuid.UUID]bool, len(held))
	for _, id := range held {
		locked[id] = true
	}
	var done, failed []uuid.UUID
	var result error
	for _, row := range rows {
		if ctx.Err() != nil {
			break
		}
		round.processed++
		if !locked[row.ObjectID] {
			round.deferred++
			failed = append(failed, row.Ticket)
			continue
		}
		// A previous DELETE may have outlived the session. Never issue another using a batch snapshot.
		referenced, err := q.FeedReclaimReferenced(ctx, sqlc.FeedReclaimReferencedParams{Ticket: row.Ticket, ObjectID: row.ObjectID})
		if errors.Is(err, pgx.ErrNoRows) {
			round.deferred++
			continue
		}
		if err != nil {
			return err
		}
		if !referenced {
			attempt, cancel := context.WithTimeout(ctx, 2*time.Second)
			started := time.Now()
			err := s.Objects.DeleteFeed(attempt, row.ObjectID, row.FileHash)
			round.deleteAttempts++
			round.deleteTime += time.Since(started)
			cancel()
			if err != nil {
				failed = append(failed, row.Ticket)
				result = errors.Join(result, err)
				continue
			}
		}
		done = append(done, row.Ticket)
	}
	if len(done)+len(failed) == 0 {
		return ctx.Err()
	}
	// A concurrent unlink gets a fresh ticket even if this scan saw a remaining shared link.
	ack, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	err = q.FinishFeedReclaims(ack, sqlc.FinishFeedReclaimsParams{Finished: done, Failed: failed})
	if err == nil {
		round.succeeded = len(done)
	}
	return errors.Join(result, err)
}
