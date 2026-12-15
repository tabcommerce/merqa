package products

import (
	"context"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// ProjectedCategory is one collection shown where an external interface still
// has a categories field (packages/contracts/catalog-collections.md §4).
type ProjectedCategory struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

// CategoriesField projects each product's collections into the categories
// field of an ERP-compatible interface. It is the one reader of that field:
// every requested product has an entry, and the entry is empty only when the
// product belongs to no collection.
func (s *Service) CategoriesField(ctx context.Context, store uuid.UUID, products []int64) (map[int64][]ProjectedCategory, error) {
	rows, err := sqlc.New(s.deps.DB).ProductCollectionProjection(ctx, products)
	if err != nil {
		return nil, err
	}
	out := make(map[int64][]ProjectedCategory, len(products))
	for _, id := range products {
		out[id] = []ProjectedCategory{}
	}
	for _, r := range rows {
		out[r.ProductID] = append(out[r.ProductID], ProjectedCategory{ID: r.ID, Name: r.Name, Slug: r.Slug})
	}
	return out, nil
}
