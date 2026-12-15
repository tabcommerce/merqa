package commerceread

import (
	"strconv"

	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"

	"tabcommerce.io/domain/storefront/data"
)

// translateVariantTitles resolves every visible variant on the page in one projection.
// Simple products use their product ID as a synthetic variant ID.
func (s *snapshot) translateVariantTitles(products []data.Product) error {
	var ids []int64
	var variants []*data.Variant
	for i := range products {
		if products[i].Type != "variable" {
			continue
		}
		for j := range products[i].Variants {
			v := &products[i].Variants[j]
			id, err := strconv.ParseInt(v.ID, 10, 64)
			if err != nil {
				return err
			}
			ids = append(ids, id)
			variants = append(variants, v)
		}
	}
	fields, err := s.translations("product_variant", ids)
	if err != nil {
		return err
	}
	for i, v := range variants {
		v.Title = pick(fields[ids[i]]["title"], v.Title)
	}
	return nil
}

type childKey struct {
	optionName string
	value      string
}

func (s *snapshot) childTitles(kind string, owners []int64) (map[int64]map[childKey]string, error) {
	if len(owners) == 0 {
		return nil, nil
	}
	rows, err := s.q.ProjectChildTitles(s.ctx, sqlc.ProjectChildTitlesParams{Kind: kind, Owners: owners, MarketID: s.sel.Market.ID, Locale: s.sel.Locale})
	if err != nil {
		return nil, err
	}
	titles := make(map[int64]map[childKey]string)
	for _, r := range rows {
		if titles[r.OwnerID] == nil {
			titles[r.OwnerID] = make(map[childKey]string)
		}
		titles[r.OwnerID][childKey{r.OptionName, r.ChildKey}] = r.Value
	}
	return titles, nil
}

// Embedded media references carry a source alt. Use the same field projection as theme image references.
func (s *snapshot) translateImageAlts(images []*data.Image) error {
	var ids []int64
	for _, img := range images {
		if img != nil && img.ID != "" {
			id, err := strconv.ParseInt(img.ID, 10, 64)
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
	}
	texts, err := s.translations("image", ids)
	if err != nil {
		return err
	}
	for _, img := range images {
		if img != nil {
			id, _ := strconv.ParseInt(img.ID, 10, 64)
			img.Alt = pick(texts[id]["alt"], img.Alt)
		}
	}
	return nil
}
