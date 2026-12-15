package themecache

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sync"

	"golang.org/x/sync/errgroup"

	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

// loadBodies reads missing document bodies. Every verified body enters the
// blob cache as soon as it arrives, so a load that fails on one object does
// not throw away the others (SF2-04).
func (c *Cache) loadBodies(ctx context.Context, q *sqlc.Queries, missing [][]byte) (map[[sha256.Size]byte][]byte, error) {
	bodies := make(map[[sha256.Size]byte][]byte, len(missing))
	if c.deps.ContentObjects == nil {
		rows, err := q.GetBlobs(ctx, missing)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			sum := sha256.Sum256(row.Body)
			if len(row.Sha256) != sha256.Size || sum != [sha256.Size]byte(row.Sha256) {
				return nil, assetstore.ErrObjectIntegrity
			}
			bodies[sum] = row.Body
			c.blobs.Add(sum, row.Body, int64(len(row.Body)))
		}
		return bodies, nil
	}

	rows, err := q.GetCanonicalThemeBlobs(ctx, missing)
	if err != nil {
		return nil, err
	}
	if len(rows) != len(missing) {
		return nil, fmt.Errorf("resolve canonical theme documents: %w", assetstore.ErrObjectMissing)
	}
	// A failed object does not cancel the others: what arrives is kept.
	var group errgroup.Group
	group.SetLimit(assetstore.ThemeObjectLanes)
	var mu sync.Mutex
	for _, row := range rows {
		group.Go(func() error {
			ref := assetstore.ThemeObjectRef{
				Kind: assetstore.ThemeFile, Generation: row.ID,
				Hash: [sha256.Size]byte(row.Sha256), Size: row.Size,
			}
			readCtx, cancel := context.WithTimeout(ctx, objectTimeout)
			defer cancel()
			body, err := c.deps.ContentObjects.Read(readCtx, ref)
			if err != nil {
				return fmt.Errorf("read canonical theme document: %w", err)
			}
			c.blobs.Add(ref.Hash, body, int64(len(body)))
			mu.Lock()
			bodies[ref.Hash] = body
			mu.Unlock()
			return nil
		})
	}
	return bodies, group.Wait()
}
