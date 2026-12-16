// Package themegc reclaims development metadata and unreferenced theme bytes.
package themegc

import (
	"context"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	platformdb "tabcommerce.io/platform/db"
)

type Service struct {
	DB        *pgxpool.Pool
	AssetsDir string
	// SnapshotsOnly limits local fallback cleanup to the objects it owns.
	SnapshotsOnly bool
	// ContentObjects is the private object store; deletion happens after the DB claim commits.
	ContentObjects interface {
		Delete(context.Context, assetstore.ThemeObjectRef) error
	}
	// RemoveAsset is the object-storage deletion boundary; nil uses the local directory.
	RemoveAsset func(string) error
	mu          sync.Mutex
	assets      directoryCursor
	staging     stagingCursor
}

func (s *Service) Close() { s.mu.Lock(); defer s.mu.Unlock(); s.assets.close(); s.staging.close() }

// Run bounds metadata work and drains private objects until the deadline below the scheduler lease.
// Writers take the shared body lock before attaching references. No store locks
// are acquired after this exclusive lock, preserving the writer lock order.
func (s *Service) Run(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var hashes [][]byte
	var stages []stage
	var err error
	if s.AssetsDir != "" {
		entries, e := s.assets.read(s.AssetsDir, 1000)
		if e != nil {
			return e
		}
		for _, entry := range entries {
			if entry.Type().IsRegular() {
				sum, e := hex.DecodeString(entry.Name())
				if e == nil && len(sum) == 32 && hex.EncodeToString(sum) == entry.Name() {
					hashes = append(hashes, sum)
				}
			}
		}
		stages, err = s.staging.read(s.AssetsDir+".staging", 100)
		if err != nil {
			return err
		}
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if err = q.LockThemeGC(ctx); err != nil {
		return err
	}
	// Each SQL statement selects at most 100 identities. Keep these explicit:
	// there is no row-by-row query loop or unbounded deletion transaction.
	if err = q.ExpireThemeUploads(ctx); err != nil {
		return err
	}
	if err = q.ExpireThemePreviews(ctx); err != nil {
		return err
	}
	if err = q.PruneThemePublications(ctx); err != nil {
		return err
	}
	if err = q.PruneThemeCreations(ctx); err != nil {
		return err
	}
	if err = q.PruneDeveloperAttempts(ctx); err != nil {
		return err
	}
	if err = q.PruneDeveloperGrants(ctx); err != nil {
		return err
	}
	if err = q.PruneThemeRevisions(ctx); err != nil {
		return err
	}
	if err = q.MarkUnreferencedThemeBlobs(ctx); err != nil {
		return err
	}
	if len(hashes) > 0 {
		if err = q.MarkUnreferencedThemeAssets(ctx, hashes); err != nil {
			return err
		}
	}
	if s.AssetsDir == "" {
		if err := q.PruneThemeUploads(ctx); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if s.AssetsDir != "" {
		var detached []string
		var active []stage
		for _, st := range stages {
			if st.detached {
				detached = append(detached, st.path)
			} else {
				active = append(active, st)
			}
		}
		err := platformdb.WithAdvisoryLock(ctx, s.DB, 1464819720, func(conn *pgxpool.Conn) error {
			return s.detachGarbage(ctx, conn, active, &detached)
		})
		// Recursive removal can block on local storage. No writer lock or
		// transaction is held; the scanner retries a partially removed tree.
		for _, path := range detached {
			if ctx.Err() != nil {
				return errors.Join(err, ctx.Err())
			}
			err = errors.Join(err, os.RemoveAll(path))
		}
		if err != nil {
			return err
		}
	}
	if s.ContentObjects != nil {
		return s.collectContent(ctx)
	}
	return nil
}

func (s *Service) detachGarbage(ctx context.Context, conn *pgxpool.Conn, stages []stage, detached *[]string) error {
	q := sqlc.New(conn)
	candidates, err := q.MatureThemeGCCandidates(ctx)
	if err != nil {
		return err
	}
	remove := s.RemoveAsset
	if remove == nil {
		remove = func(hash string) error {
			e := os.Remove(filepath.Join(s.AssetsDir, hash))
			if errors.Is(e, fs.ErrNotExist) {
				return nil
			}
			return e
		}
	}
	for _, sum := range candidates {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = remove(hex.EncodeToString(sum)); err != nil {
			return err
		}
	}
	if len(stages) > 0 {
		args := sqlc.ThemeStagingOwnersParams{}
		for _, st := range stages {
			args.Stores = append(args.Stores, st.store)
			args.Operations = append(args.Operations, st.operation)
		}
		owners, e := q.ThemeStagingOwners(ctx, args)
		if e != nil {
			return e
		}
		byKey := map[string]sqlc.ThemeStagingOwnersRow{}
		for _, owner := range owners {
			byKey[owner.StoreID.String()+"/"+owner.OperationID.String()] = owner
		}
		for _, st := range stages {
			owner, ok := byKey[st.store.String()+"/"+st.operation.String()]
			if !ok || owner.Active {
				continue
			}
			if owner.StoreExists && !owner.OperationExists && time.Since(st.modified) < 24*time.Hour {
				continue
			}
			if err = ctx.Err(); err != nil {
				return err
			}
			// Detach with one same-directory rename. A later writer can reuse the
			// original name. The scanner also finds detached trees after a restart.
			path := filepath.Join(filepath.Dir(st.path), ".gc-"+uuid.NewString())
			if err = os.Rename(st.path, path); errors.Is(err, fs.ErrNotExist) {
				continue
			} else if err != nil {
				return err
			}
			*detached = append(*detached, path)
		}
	}

	// A crash after an unlink leaves a mature candidate, and an absent file can be collected again.
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.DeleteCollectedThemeBlobs(ctx, candidates); err != nil {
			return err
		}
		if err := q.DeleteCollectedThemeCandidates(ctx, candidates); err != nil {
			return err
		}
		return q.PruneThemeUploads(ctx)
	})
}
