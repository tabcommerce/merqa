package stages

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/products"
)

type SourceTerm struct {
	ID                                json.Number
	Taxonomy, Name, Slug, Description string
}

func AssignProductTerms(ctx context.Context, tx pgx.Tx, product int64, terms json.RawMessage, options []products.ProductOptionInput, lookup func(string, int64) (int64, error), skipped func(string, int64) bool) error {
	tags, brands := []int64{}, []int64{}

	var refs map[string][]int64
	if len(terms) > 0 && terms[0] == '{' {
		if err := json.Unmarshal(terms, &refs); err != nil {
			return err
		}
	}
	for _, taxonomy := range slices.Sorted(maps.Keys(refs)) {
		for _, id := range refs[taxonomy] {
			if taxonomy != "product_tag" && taxonomy != "product_brand" {
				continue
			}
			if skipped(taxonomy, id) {
				continue
			}
			native, err := lookup(taxonomy, id)
			if err != nil {
				return err
			}
			if native == 0 {
				return errors.New("unknown source catalog term")
			}
			if taxonomy == "product_tag" {
				tags = append(tags, native)
			} else {
				brands = append(brands, native)
			}
		}
	}
	return products.ImportTermAssignments(ctx, tx, product, tags, brands, options)
}
