// Package stages maps read-only Woo exports into native import operations.
package stages

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/domain/platformevents"
)

// WriteCategories consumes the complete term inventory so parent-first handle allocation
// and descendant membership span source pages. Product assignments use term taxonomy IDs,
// while category identity and the parent reference both use WordPress term IDs.
func WriteCategories(ctx context.Context, tx pgx.Tx, store, source uuid.UUID, terms []json.RawMessage, members map[int64][]int64) ([]products.CategoryCollection, error) {
	var categories []products.SourceCategory
	for _, raw := range terms {
		var t struct {
			ID, Parent                              json.Number
			TermID                                  json.Number `json:"term_id"`
			Taxonomy, Name, Slug, Description, Path string
		}
		if err := json.Unmarshal(raw, &t); err != nil {
			return nil, err
		}
		if t.Taxonomy != "product_cat" {
			continue
		}
		id, e1 := t.ID.Int64()
		term, e2 := t.TermID.Int64()
		parent, e3 := t.Parent.Int64()
		if e1 != nil || id <= 0 || e2 != nil || e3 != nil {
			return nil, fmt.Errorf("invalid source category identity")
		}
		categories = append(categories, products.SourceCategory{ID: term, ParentID: parent, Name: t.Name, Slug: t.Slug, Description: t.Description, Path: t.Path, ProductIDs: members[id]})
	}
	return products.ImportCategories(platformevents.WithImportContext(ctx), tx, store, source, categories)
}
