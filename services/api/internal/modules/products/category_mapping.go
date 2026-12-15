package products

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/storefront/redirectpath"
)

// SourceCategory is one original-language category of an import source
// (packages/contracts/catalog-collections.md §2.2). A translated term is not a
// category and is never passed here.
type SourceCategory struct {
	ID             int64
	ParentID       int64 // 0, or a parent missing from the run: a top-level category
	Name           string
	Slug           string
	Description    string
	ImageID        int64 // native media ID, 0 for none
	SEOTitle       string
	SEODescription string
	Path           string  // the category's public path in the source store
	ProductIDs     []int64 // native IDs of the products directly assigned
}

// CategoryCollection is the stable mapping of one source category.
type CategoryCollection struct {
	CategoryID   int64
	CollectionID int64
	Created      bool // false on every run after the one that made the collection
}

// ConvertSourceCategories turns each category of one source into one manual
// collection and records the mapping. It is safe to repeat: a category that
// already has a receipt keeps its collection, and a later run only adds the
// memberships the source assigns since. Nothing is written when it fails.
func (s *Service) ConvertSourceCategories(ctx context.Context, store, source uuid.UUID, categories []SourceCategory) ([]CategoryCollection, error) {
	var rows []CategoryCollection
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		var err error
		rows, err = convertCategories(ctx, tx, store, source, categories, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// SourceCategoryCollection is the one reader of the mapping. An unknown pair
// has no collection.
func (s *Service) SourceCategoryCollection(ctx context.Context, store, source uuid.UUID, category int64) (int64, bool, error) {
	id, err := sqlc.New(s.deps.DB).ConversionCollection(ctx, sqlc.ConversionCollectionParams{SourceID: source, CategoryID: category})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

// planCategories validates one run and returns the categories parents first,
// then by source ID, with the products of each category and its descendants.
func planCategories(categories []SourceCategory) ([]SourceCategory, map[int64][]int64, error) {
	byID, paths := map[int64]SourceCategory{}, map[string]bool{}
	order := slices.Clone(categories)
	for i, c := range order {
		path, valid := redirectpath.Path(c.Path)
		if !valid {
			return nil, nil, catalogInvalid("Invalid source category path.")
		}
		c.Path, order[i].Path = path, path
		if _, repeated := byID[c.ID]; c.ID <= 0 || repeated || c.ParentID < 0 || strings.TrimSpace(c.Name) == "" || paths[c.Path] {
			return nil, nil, catalogInvalid("Source categories need distinct IDs and paths and a name.")
		}
		for _, id := range c.ProductIDs {
			if id <= 0 {
				return nil, nil, catalogInvalid("A source category names a product that is not in this store.")
			}
		}
		byID[c.ID], paths[c.Path] = c, true
	}
	depth := map[int64]int{}
	for _, c := range categories {
		n := 0
		for at, ok := byID[c.ParentID]; ok; at, ok = byID[at.ParentID] {
			if n++; n > len(categories) {
				return nil, nil, catalogInvalid("Source categories form a cycle.")
			}
		}
		depth[c.ID] = n
	}
	slices.SortFunc(order, func(a, b SourceCategory) int {
		return cmp.Or(cmp.Compare(depth[a.ID], depth[b.ID]), cmp.Compare(a.ID, b.ID))
	})
	members := map[int64][]int64{}
	for _, c := range slices.Backward(order) {
		ids := append(members[c.ID], c.ProductIDs...)
		slices.Sort(ids)
		members[c.ID] = slices.Compact(ids)
		if _, ok := byID[c.ParentID]; ok {
			members[c.ParentID] = append(members[c.ParentID], members[c.ID]...)
		}
	}
	return order, members, nil
}

func createConvertedCollection(ctx context.Context, tx pgx.Tx, store uuid.UUID, c SourceCategory, members []int64, taken map[string]bool) (int64, error) {
	q := sqlc.New(tx)
	base := strings.Trim(slugSeparator.ReplaceAllString(strings.ToLower(c.Slug), "-"), "-")
	if base == "" {
		base = "collection"
	}
	handle := base
	for n := 2; taken[handle]; n++ {
		handle = base + "-" + strconv.Itoa(n)
	}
	taken[handle] = true
	description, err := content.CleanRichHTML(c.Description)
	if err != nil {
		return 0, err
	}
	var image []byte
	if c.ImageID > 0 {
		image, err = q.GetMediaImage(ctx, c.ImageID)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, catalogInvalid("A source category names an image that is not in this store.")
		}
		if err != nil {
			return 0, err
		}
	}
	if members == nil {
		members = []int64{}
	}
	sources, err := json.Marshal([]content.CollectionSource{{ProductIDs: members, ExcludedProductIDs: []int64{}}})
	if err != nil {
		return 0, err
	}
	id, err := q.CreateConvertedCollection(ctx, sqlc.CreateConvertedCollectionParams{Title: strings.TrimSpace(c.Name), Slug: handle,
		Description: description, Image: image, Sources: sources, SeoTitle: c.SEOTitle, SeoDescription: c.SEODescription})
	if err != nil {
		return 0, err
	}
	return id, content.RecomputeMemberships(ctx, tx, store, id)
}

// addCollectionMembers adds the source's memberships a mapped collection lacks.
// It removes nothing, and a collection the merchant deleted stays deleted.
func addCollectionMembers(ctx context.Context, tx pgx.Tx, store uuid.UUID, collection int64, members []int64) error {
	q := sqlc.New(tx)
	row, err := q.LockProductCollectionMemberships(ctx, collection)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	missing := slices.DeleteFunc(slices.Clone(members), func(id int64) bool { return slices.Contains(row.Members, id) })
	if len(missing) == 0 {
		return nil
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
	first := &sources[0]
	for _, id := range missing {
		if !slices.Contains(first.ProductIDs, id) {
			first.ProductIDs = append(first.ProductIDs, id)
		}
	}
	first.ExcludedProductIDs = slices.DeleteFunc(first.ExcludedProductIDs, func(id int64) bool { return slices.Contains(missing, id) })
	raw, err := json.Marshal(sources)
	if err != nil {
		return err
	}
	if _, err = q.SaveManualCollectionSources(ctx, sqlc.SaveManualCollectionSourcesParams{CollectionID: collection, Version: row.Version, Sources: raw}); err != nil {
		return err
	}
	return content.RecomputeMemberships(ctx, tx, store, collection)
}
