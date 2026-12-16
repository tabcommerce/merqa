package seo

import (
	"context"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

// CatalogResource is the canonical object selected by the catalog reader.
type CatalogResource struct {
	Type   string
	ID     int64
	Path   string // Native path, before translation into the requesting language.
	BlogID int64  // An article also translates its parent blog.
}

// ReadCatalogAlternates is called within the same snapshot that admitted
// resource. Projection errors are not equivalent to missing translations.
func ReadCatalogAlternates(ctx context.Context, q *sqlc.Queries, store uuid.UUID, resource CatalogResource, dir *data.MarketDirectory, visible map[string]int) ([]data.Alternate, error) {
	if dir == nil {
		return []data.Alternate{}, nil
	}
	if resource.ID == 0 {
		return CatalogAlternates(dir, visible, resource.Path, nil), nil
	}
	args := sqlc.CatalogAlternateSlugsParams{ObjectType: resource.Type, ObjectIds: []int64{resource.ID}}
	if resource.BlogID != 0 {
		args.ObjectIds = append(args.ObjectIds, resource.BlogID)
	}
	for _, m := range dir.Markets {
		if _, ok := visible[m.ID]; !ok {
			continue
		}
		for _, p := range m.Paths {
			args.Markets = append(args.Markets, m.ID)
			args.Locales = append(args.Locales, p.Locale)
		}
	}
	if len(args.Markets) == 0 {
		return []data.Alternate{}, nil
	}
	rows, err := q.CatalogAlternateSlugs(ctx, args)
	if err != nil {
		return nil, err
	}
	slugs := make(map[data.Context]string, len(rows))
	parents := map[data.Context]string{}
	for _, r := range rows {
		key := data.Context{Market: r.MarketID, Locale: r.Locale}
		if r.ObjectID == resource.BlogID {
			parents[key] = r.Value
		} else {
			slugs[key] = r.Value
		}
	}
	return localizedAlternates(dir, visible, resource.Path, slugs, parents), nil
}
