package themes

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
)

var ErrContentReservation = errors.New("theme content reservation is unavailable; retry the operation")

// StageObject protects a generation before accessing storage. The caller checks
// authorization before staging and consumes the returned lease when committing
// a reference. An unconsumed reservation expires after a bounded interval.
func StageObject(ctx context.Context, db *pgxpool.Pool, store uuid.UUID, objects *assetstore.ThemeObjects, ref assetstore.ThemeObjectRef, body []byte) (assetstore.ThemeObjectRef, pgtype.Timestamptz, error) {
	rows, err := stageObjects(ctx, db, store, objects, ref.Kind, map[[sha256.Size]byte][]byte{ref.Hash: body})
	if err != nil {
		return ref, pgtype.Timestamptz{}, err
	}
	ref.Generation = rows[0].ID
	return ref, pgtype.Timestamptz{Time: rows[0].ProtectedUntil, Valid: true}, nil
}

// ponytail: one Standard R2 PUT per new generation costs at most $0.09/day
// at $4.50/million (before rounding; excludes retries and repairs). Allow ten
// 2,000-file imports or sixteen 64 MiB imports. Move to plan-specific limits
// if legitimate store usage regularly reaches either ceiling.
const (
	dailyThemeObjectLimit = 20_000
	dailyThemeByteLimit   = 1 << 30
)

type WriteBudgetError struct{ RetryAfter int32 }

func (*WriteBudgetError) Error() string {
	return "The store has reached its daily theme object write budget."
}

func (s *Service) writerObjects() *assetstore.ThemeObjects {
	if s.deps.ContentObjects != nil {
		return s.deps.ContentObjects
	}
	return s.deps.MirrorObjects
}

func (s *Service) StageFiles(ctx context.Context, store uuid.UUID, files map[string][]byte) error {
	objects := s.writerObjects()
	if objects == nil || len(files) == 0 {
		return nil
	}
	byHash := map[[sha256.Size]byte][]byte{}
	for _, body := range files {
		byHash[sha256.Sum256(body)] = body
	}
	_, err := stageObjects(ctx, s.deps.DB, store, objects, assetstore.ThemeFile, byHash)
	return err
}

// All merchant staging passes an authenticated store. Only platform catalog
// packages and platform-owned font faces have no tenant budget.
func stageObjects(ctx context.Context, db *pgxpool.Pool, store uuid.UUID, objects *assetstore.ThemeObjects, kind assetstore.ThemeObjectKind, byHash map[[sha256.Size]byte][]byte) ([]sqlc.ReserveThemeContentBatchRow, error) {
	params := sqlc.ReserveThemeContentBatchParams{Kind: string(kind)}
	newIDs := make(map[uuid.UUID]int64, len(byHash))
	for hash, body := range byHash {
		id := uuid.New()
		size := int64(len(body))
		newIDs[id] = size
		params.Ids = append(params.Ids, id)
		params.Hashes = append(params.Hashes, hash[:])
		params.Sizes = append(params.Sizes, size)
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	rows, err := reserveObjects(ctx, db, store, params, newIDs)
	if isDeadlock(err) {
		rows, err = reserveObjects(ctx, db, store, params, newIDs)
	}
	if err != nil {
		return nil, fmt.Errorf("reserve: %w", err)
	}
	workers, workCtx := errgroup.WithContext(ctx)
	workers.SetLimit(8)
	confirm := sqlc.VerifyThemeContentBatchParams{}
	for _, row := range rows {
		sum := [sha256.Size]byte(row.Sha256)
		body := byHash[sum]
		confirm.ObjectIds = append(confirm.ObjectIds, row.ID)
		confirm.LeaseEnds = append(confirm.LeaseEnds, pgtype.Timestamptz{Time: row.ProtectedUntil, Valid: true})
		workers.Go(func() error {
			ref := assetstore.ThemeObjectRef{Kind: kind, Hash: sum, Size: int64(len(body)), Generation: row.ID}
			// A verified, leased generation needs only an existence check; its
			// bytes were confirmed when it was verified and never change.
			if row.Verified {
				present, err := objects.Present(workCtx, ref)
				if err != nil {
					return err
				}
				if present {
					return nil
				}
			}
			return objects.Put(workCtx, ref, body)
		})
	}
	if err := workers.Wait(); err != nil {
		return nil, err
	}
	q := sqlc.New(db)
	count, err := q.VerifyThemeContentBatch(ctx, confirm)
	if isDeadlock(err) {
		count, err = q.VerifyThemeContentBatch(ctx, confirm)
	}
	if err != nil {
		return nil, fmt.Errorf("verify: %w", err)
	}
	if count != int64(len(rows)) {
		err = ErrContentReservation
	}
	return rows, err
}

// The proposed generation IDs distinguish an insert from reuse even when a
// different store concurrently reserves the same hash. The SQL locks hashes
// in sorted order. Any rejected charge rolls back the entire reservation.
func reserveObjects(ctx context.Context, db *pgxpool.Pool, store uuid.UUID, params sqlc.ReserveThemeContentBatchParams, newIDs map[uuid.UUID]int64) ([]sqlc.ReserveThemeContentBatchRow, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	q := sqlc.New(tx)
	if store != uuid.Nil {
		if err := q.LockThemeBudget(ctx); err != nil {
			return nil, err
		}
	}
	rows, err := q.ReserveThemeContentBatch(ctx, params)
	if err != nil {
		return nil, err
	}
	if len(rows) != len(params.Ids) {
		return nil, ErrContentReservation
	}
	charge := sqlc.ChargeThemeObjectsParams{MaxObjects: dailyThemeObjectLimit, MaxBytes: dailyThemeByteLimit}
	for _, row := range rows {
		if size, created := newIDs[row.ID]; created {
			charge.Objects++
			charge.Bytes += size
		}
	}
	if store != uuid.Nil && charge.Objects > 0 {
		n, err := q.ChargeThemeObjects(ctx, charge)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			seconds, err := q.ThemeBudgetRetrySeconds(ctx)
			if err != nil {
				return nil, err
			}
			return nil, &WriteBudgetError{RetryAfter: seconds}
		}
	}
	return rows, tx.Commit(ctx)
}

func isDeadlock(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "40P01"
}

type contentNeeds map[[sha256.Size]byte]int64

func (n contentNeeds) add(hash []byte, size int64) {
	n[[sha256.Size]byte(hash)] = size
}

func (n contentNeeds) hashes() [][]byte {
	hashes := make([][]byte, 0, len(n))
	for hash := range n {
		hashes = append(hashes, hash[:])
	}
	return hashes
}

// resolveThemeContent consumes hashes from an already authorized manifest.
func resolveThemeContent(ctx context.Context, q *sqlc.Queries, needs contentNeeds, lease bool) ([]assetstore.ThemeObjectRef, error) {
	var rows []sqlc.ResolveThemeContentRow
	if lease {
		protected, err := q.ProtectThemeContentForRead(ctx, needs.hashes())
		if err != nil {
			return nil, err
		}
		for _, row := range protected {
			rows = append(rows, sqlc.ResolveThemeContentRow(row))
		}
	} else {
		var err error
		rows, err = q.ResolveThemeContent(ctx, needs.hashes())
		if err != nil {
			return nil, err
		}
	}
	if len(rows) != len(needs) {
		return nil, ErrRevisionIncomplete
	}
	refs := make([]assetstore.ThemeObjectRef, 0, len(rows))
	for _, row := range rows {
		hash := [sha256.Size]byte(row.Sha256)
		if row.Size != needs[hash] {
			return nil, ErrRevisionIncomplete
		}
		refs = append(refs, assetstore.ThemeObjectRef{Kind: assetstore.ThemeFile, Hash: hash, Size: row.Size, Generation: row.ID})
	}
	return refs, nil
}

func (s *Service) readThemeContent(ctx context.Context, refs []assetstore.ThemeObjectRef) (map[[sha256.Size]byte][]byte, error) {
	var mu sync.Mutex
	bodies := make(map[[sha256.Size]byte][]byte, len(refs))
	workers, ctx := errgroup.WithContext(ctx)
	workers.SetLimit(8)
	for _, ref := range refs {
		workers.Go(func() error {
			body, err := s.deps.ContentObjects.Read(ctx, ref)
			if err != nil {
				return errors.Join(ErrRevisionIncomplete, err)
			}
			mu.Lock()
			bodies[ref.Hash] = body
			mu.Unlock()
			return nil
		})
	}
	return bodies, workers.Wait()
}
