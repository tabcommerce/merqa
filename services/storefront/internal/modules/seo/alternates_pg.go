package seo

import (
	"context"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

// CatalogResource is the canonical object selected by the catalog reader.
type CatalogResource struct {
	Type string
	ID   int64
	Path string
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
	args := sqlc.CatalogAlternateSlugsParams{ObjectType: resource.Type, ObjectID: resource.ID}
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
	for _, r := range rows {
		slugs[data.Context{Market: r.MarketID, Locale: r.Locale}] = r.Value
	}
	return CatalogAlternates(dir, visible, resource.Path, slugs), nil
}
