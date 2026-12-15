package products

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type ProductCollection struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Version  string `json:"version"`
	Mode     string `json:"mode" enum:"manual,automated"`
	Syncing  bool   `json:"syncing"`
	Included bool   `json:"included"`
}

func (s *Service) Collections(ctx context.Context, store uuid.UUID, id int64) ([]ProductCollection, error) {
	if _, err := s.Get(ctx, store, id); err != nil {
		return nil, err
	}
	rows, err := sqlc.New(s.deps.DB).ListProductCollectionMemberships(ctx, id)
	out := make([]ProductCollection, 0, len(rows))
	for _, row := range rows {
		out = append(out, ProductCollection{ID: row.ID, Title: row.Title, Mode: row.Mode, Version: strconv.FormatInt(row.Version, 10), Included: true})
	}
	return out, err
}
func (s *Service) SetCollection(ctx context.Context, a audit.Actor, id, cid int64, version string, included bool) (ProductCollection, error) {
	in := CollectionBatch{ProductIDs: []int64{id}, CollectionID: cid, ExpectedVersion: version, Included: included}
	out, _, err := s.setMemberships(ctx, a.StoreID, in)
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "product.collection", ResourceType: "product", ResourceID: adminerr.ID(id), Request: in, After: out}, err)
	return out, err
}

// CollectionBatch updates a bounded selection in one Bridge operation.
type CollectionBatch struct {
	ProductIDs      []int64 `json:"product_ids" minItems:"1" maxItems:"100" uniqueItems:"true"`
	CollectionID    int64   `json:"collection_id" minimum:"1"`
	ExpectedVersion string  `json:"expected_version" minLength:"1" maxLength:"64"`
	Included        bool    `json:"included"`
}
type CollectionBatchResult struct {
	Version   string `json:"version"`
	Updated   int    `json:"updated"`
	Unchanged int    `json:"unchanged"`
}

func (s *Service) SetCollectionBatch(ctx context.Context, actor audit.Actor, in CollectionBatch) (CollectionBatchResult, error) {
	_, out, err := s.setMemberships(ctx, actor.StoreID, in)
	s.deps.Audit.Record(ctx, actor, audit.Write{Action: "product.collection_batch", ResourceType: "collection", ResourceID: adminerr.ID(in.CollectionID), Request: in, After: out}, err)
	return out, err
}

func (s *Service) setMemberships(ctx context.Context, store uuid.UUID, in CollectionBatch) (ProductCollection, CollectionBatchResult, error) {
	var item ProductCollection
	var out CollectionBatchResult
	if len(in.ProductIDs) == 0 || len(in.ProductIDs) > 100 {
		return item, out, ErrBatchInvalid
	}
	seen := map[int64]bool{}
	for _, id := range in.ProductIDs {
		if id <= 0 || seen[id] {
			return item, out, ErrBatchInvalid
		}
		seen[id] = true
	}
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockNativeCatalogWrites(ctx); err != nil {
			return err
		}
		n, err := q.CountExistingNativeProducts(ctx, in.ProductIDs)
		if err != nil {
			return err
		}
		if int(n) != len(in.ProductIDs) {
			return ErrNotFound
		}
		row, err := q.LockProductCollectionMemberships(ctx, in.CollectionID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if row.Mode != "manual" {
			return catalogInvalid("Smart collections are controlled by their conditions.")
		}
		if strconv.FormatInt(row.Version, 10) != in.ExpectedVersion {
			return &adminerr.ConflictError{}
		}
		var sources []content.CollectionSource
		if len(row.Sources) > 0 {
			if err = json.Unmarshal(row.Sources, &sources); err != nil {
				return err
			}
		}
		if len(sources) == 0 {
			sources = []content.CollectionSource{{ProductIDs: row.Members, ExcludedProductIDs: []int64{}}}
		}
		for _, src := range sources {
			if src.Rules != nil && len(src.Rules.Conditions) > 0 {
				return catalogInvalid("Smart collections are controlled by their conditions.")
			}
		}

		for _, id := range in.ProductIDs {
			configured := false
			for _, src := range sources {
				if slices.Contains(src.ProductIDs, id) && !slices.Contains(src.ExcludedProductIDs, id) {
					configured = true
					break
				}
			}
			if configured == in.Included && slices.Contains(row.Members, id) == in.Included {
				out.Unchanged++
				continue
			}

			out.Updated++
			if configured == in.Included {
				continue
			}
			for i := range sources {
				sources[i].ProductIDs = slices.DeleteFunc(sources[i].ProductIDs, func(v int64) bool { return v == id })
				sources[i].ExcludedProductIDs = slices.DeleteFunc(sources[i].ExcludedProductIDs, func(v int64) bool { return v == id })
			}
			if in.Included {
				sources[0].ProductIDs = append(sources[0].ProductIDs, id)
			}
		}
		if out.Updated > 0 {
			if in.Included && len(sources[0].ProductIDs) > 5000 {
				return catalogInvalid("A manual selection may contain up to 5000 products.")
			}
			raw, err := json.Marshal(sources)
			if err != nil {
				return err
			}
			n, err := q.SaveManualCollectionSources(ctx, sqlc.SaveManualCollectionSourcesParams{CollectionID: in.CollectionID, Version: row.Version, Sources: raw})
			if err != nil {
				return err
			}
			if n != 1 {
				return &adminerr.ConflictError{}
			}
			if err = content.RecomputeMemberships(ctx, tx, store, in.CollectionID); err != nil {
				return err
			}
			row.Version++
		}
		out.Version = strconv.FormatInt(row.Version, 10)
		item = ProductCollection{ID: in.CollectionID, Title: row.Title.String, Mode: row.Mode, Version: out.Version, Included: in.Included}
		return nil
	})
	return item, out, err
}
