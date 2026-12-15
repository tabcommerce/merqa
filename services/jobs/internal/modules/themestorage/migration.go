package themestorage

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
)

type Mode string

const (
	Audit     Mode = "audit"
	Backfill  Mode = "backfill"
	Reconcile Mode = "reconcile"
	MaxBatch       = 16
)

type Migration struct {
	DB        *pgxpool.Pool
	Objects   *assetstore.ThemeObjects
	AssetsDir string
}

type Issue struct {
	SHA256 [sha256.Size]byte
	Reason string
}

type Batch struct {
	After    []byte
	Done     bool
	Scanned  int
	Verified int
	Bytes    int64
	Issues   []Issue
}

type copyItem struct {
	ref  assetstore.ThemeObjectRef
	body []byte
}

func (m Migration) Step(ctx context.Context, mode Mode, after []byte, limit int) (Batch, error) {
	if limit <= 0 || limit > MaxBatch || (len(after) != 0 && len(after) != sha256.Size) {
		return Batch{}, errors.New("invalid theme backfill cursor or batch size")
	}
	if mode != Audit && mode != Backfill && mode != Reconcile {
		return Batch{}, errors.New("invalid theme backfill mode")
	}
	if mode != Audit && m.Objects == nil {
		return Batch{}, errors.New("private theme object backend is required")
	}
	if after == nil {
		after = []byte{} // The first key follows the empty bytea, not SQL NULL.
	}
	q := sqlc.New(m.DB)
	rows, err := q.NextLegacyThemeContent(ctx, sqlc.NextLegacyThemeContentParams{AfterHash: after, BatchSize: int32(limit)})
	if err != nil {
		return Batch{}, err
	}
	out := Batch{After: after, Done: len(rows) < limit, Scanned: len(rows)}
	observed := make([]error, len(rows))
	if mode != Audit {
		var reads errgroup.Group
		reads.SetLimit(8)
		for i, row := range rows {
			observed[i] = assetstore.ErrObjectMissing
			ref := contentRef(row)
			if !row.ObjectID.Valid || row.MaximumSize != row.Size || ref.Size < 0 || ref.Size > assetstore.MaxThemeObjectBytes {
				continue
			}
			reads.Go(func() error {
				_, observed[i] = m.Objects.Read(ctx, ref)
				return nil
			})
		}
		_ = reads.Wait()
	}
	var pending []sqlc.NextLegacyThemeContentRow
	bodyHashes := make([][]byte, 0, len(rows))
	for i, row := range rows {
		out.After = row.Sha256
		ref := contentRef(row)
		out.Bytes += ref.Size
		if row.MaximumSize != row.Size || ref.Size < 0 || ref.Size > assetstore.MaxThemeObjectBytes {
			out.Issues = append(out.Issues, Issue{ref.Hash, "inconsistent_manifest_size"})
			continue
		}
		if mode != Audit {
			err := observed[i]
			if err == nil {
				out.Verified++
				continue
			}
			if mode == Reconcile || !(errors.Is(err, assetstore.ErrObjectMissing) || errors.Is(err, assetstore.ErrObjectIntegrity)) {
				out.Issues = append(out.Issues, Issue{ref.Hash, objectIssue(err)})
				continue
			}
		}
		pending = append(pending, row)
		bodyHashes = append(bodyHashes, row.Sha256)
	}
	if len(pending) == 0 {
		return out, ctx.Err()
	}
	legacy, err := q.LegacyPlatformThemeBodies(ctx, bodyHashes)
	if err != nil {
		return Batch{}, err
	}
	bodies := map[[sha256.Size]byte][]byte{}
	for _, row := range legacy {
		bodies[[sha256.Size]byte(row.Sha256)] = row.Body
	}
	var copies []copyItem
	for _, row := range pending {
		ref := contentRef(row)
		body, ok := bodies[ref.Hash]
		var readErr error
		if !ok || !matches(ref, body) {
			body, readErr = m.readLegacy(row, ref)
		}
		if readErr != nil || !matches(ref, body) {
			out.Issues = append(out.Issues, Issue{ref.Hash, "missing_or_invalid_legacy_source"})
		} else if mode == Audit {
			out.Verified++
		} else {
			copies = append(copies, copyItem{ref, body})
		}
	}
	if len(copies) != 0 {
		if err := m.copyBatch(ctx, q, copies, &out); err != nil {
			return Batch{}, err
		}
	}
	return out, ctx.Err()
}

func contentRef(row sqlc.NextLegacyThemeContentRow) assetstore.ThemeObjectRef {
	return assetstore.ThemeObjectRef{
		Kind: assetstore.ThemeFile, Hash: [sha256.Size]byte(row.Sha256), Size: int64(row.Size),
		Generation: uuid.UUID(row.ObjectID.Bytes),
	}
}

func (m Migration) readLegacy(row sqlc.NextLegacyThemeContentRow, ref assetstore.ThemeObjectRef) ([]byte, error) {
	if m.AssetsDir == "" {
		return nil, assetstore.ErrObjectMissing
	}
	if row.PublicAsset {
		if body, err := readFile(filepath.Join(m.AssetsDir, ref.SHA256()), ref); err == nil {
			return body, nil
		}
	}
	if row.StageStore != uuid.Nil && row.StageOperation != uuid.Nil {
		stage := filepath.Join(m.AssetsDir+".staging", row.StageStore.String(), row.StageOperation.String(), ref.SHA256())
		return readFile(stage, ref)
	}
	return nil, assetstore.ErrObjectMissing
}

func readFile(path string, ref assetstore.ThemeObjectRef) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, ref.Size+1))
	if err == nil && !matches(ref, body) {
		err = assetstore.ErrObjectIntegrity
	}
	return body, err
}

func matches(ref assetstore.ThemeObjectRef, body []byte) bool {
	return int64(len(body)) == ref.Size && sha256.Sum256(body) == ref.Hash
}

func objectIssue(err error) string {
	switch {
	case errors.Is(err, assetstore.ErrObjectMissing):
		return "missing_object"
	case errors.Is(err, assetstore.ErrObjectIntegrity):
		return "corrupt_object"
	default:
		return "object_backend_unavailable"
	}
}

func (m Migration) copyBatch(ctx context.Context, q *sqlc.Queries, copies []copyItem, out *Batch) error {
	req := sqlc.ReserveLegacyThemeContentBatchParams{}
	for _, item := range copies {
		req.Hashes = append(req.Hashes, append([]byte(nil), item.ref.Hash[:]...))
		req.Sizes = append(req.Sizes, item.ref.Size)
	}
	reservations, err := q.ReserveLegacyThemeContentBatch(ctx, req)
	if err != nil {
		return err
	}
	byHash := map[[sha256.Size]byte]sqlc.ReserveLegacyThemeContentBatchRow{}
	for _, row := range reservations {
		byHash[[sha256.Size]byte(row.Sha256)] = row
	}
	verified := sqlc.VerifyLegacyThemeContentBatchParams{}
	byID := map[uuid.UUID][sha256.Size]byte{}
	budget, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var writes errgroup.Group
	writes.SetLimit(8)
	results := make([]error, len(copies))
	for i, item := range copies {
		ref := item.ref
		row, ok := byHash[ref.Hash]
		if !ok {
			continue
		}
		ref.Generation = row.ID
		writes.Go(func() error {
			results[i] = m.Objects.Put(budget, ref, item.body)
			return nil
		})
	}
	_ = writes.Wait()
	for i, item := range copies {
		ref := item.ref
		row, ok := byHash[ref.Hash]
		if !ok {
			out.Issues = append(out.Issues, Issue{ref.Hash, "reservation_unavailable"})
			continue
		}
		if err := results[i]; err != nil {
			out.Issues = append(out.Issues, Issue{ref.Hash, objectIssue(err)})
			continue
		}
		verified.ObjectIds = append(verified.ObjectIds, row.ID)
		verified.LeaseEnds = append(verified.LeaseEnds, pgtype.Timestamptz{Time: row.ProtectedUntil, Valid: true})
		byID[row.ID] = ref.Hash
	}
	confirmed, err := q.VerifyLegacyThemeContentBatch(ctx, verified)
	if err != nil {
		return err
	}
	out.Verified += len(confirmed)
	for _, id := range confirmed {
		delete(byID, id)
	}
	for _, sum := range byID {
		out.Issues = append(out.Issues, Issue{sum, "reservation_expired"})
	}
	return nil
}

// ReconcilePrivateReferences checks the objects that have dedicated generation
// foreign keys rather than hash-only theme file manifests.
func (m Migration) ReconcilePrivateReferences(ctx context.Context, limit int) (int, error) {
	if m.Objects == nil || limit <= 0 || limit > MaxBatch {
		return 0, errors.New("private reference reconciliation requires an object backend and a valid batch size")
	}
	q := sqlc.New(m.DB)
	count := 0
	cursor := uuid.Nil
	for {
		rows, err := q.NextReferencedPrivateThemeObjects(ctx, sqlc.NextReferencedPrivateThemeObjectsParams{AfterID: cursor, BatchSize: int32(limit)})
		if err != nil {
			return count, err
		}
		for _, row := range rows {
			cursor = row.ID
			ref := assetstore.ThemeObjectRef{Kind: assetstore.ThemeObjectKind(row.Kind), Generation: row.ID,
				Hash: [sha256.Size]byte(row.Sha256), Size: row.Size}
			if !row.Verified || row.Retiring {
				return count, fmt.Errorf("private object %s has no verified generation", ref.SHA256())
			}
			if _, err := m.Objects.Read(ctx, ref); err != nil {
				return count, fmt.Errorf("private object %s: %s", ref.SHA256(), objectIssue(err))
			}
			count++
		}
		if len(rows) < limit {
			return count, nil
		}
	}
}
