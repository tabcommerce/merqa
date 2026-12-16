package commerceread

import (
	"context"
	"time"

	"github.com/google/uuid"

	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/modules/reviews"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

const sitemapPageSize = 500

// Sitemap answers a market language's sitemap summary (kind "") or one page of
// a kind. URLs carry the market language's prefix and its translated slugs.
func (r Reader) Sitemap(ctx context.Context, store uuid.UUID, sel markets.Selection, kind string, page int) (*storeapi.SitemapSummary, []storeapi.SitemapEntry, error) {
	var summary *storeapi.SitemapSummary
	var entries []storeapi.SitemapEntry
	err := r.read(ctx, store, sel.Context(), func(s *snapshot) error {
		if kind != "" && page < 1 {
			return storeapi.NotFound("No such sitemap page.")
		}
		var products []sqlc.NativeSitemapProductsRow
		if kind == "" || kind == "products" {
			filter, err := s.market.ListingFilter()
			if err != nil {
				return err
			}
			products, err = s.q.NativeSitemapProducts(ctx, sqlc.NativeSitemapProductsParams{
				OpenCatalog: filter.Open, ProductIds: filter.Products, ExcludedVariants: filter.ExcludedVariants,
				Summary: kind == "", StartAt: int64(max(page-1, 0)) * sitemapPageSize, PageSize: sitemapPageSize,
			})
			if err != nil {
				return err
			}
		}
		if kind == "" {
			if len(products) != 1 {
				return ErrUnavailable
			}
			counts, err := s.q.NativeSitemapCounts(ctx)
			if err != nil {
				return err
			}
			// The home page is always listed with the pages.
			summary = &storeapi.SitemapSummary{PageSize: sitemapPageSize, Counts: map[string]int{
				"pages": int(counts.Pages) + 1, "products": int(products[0].Total), "collections": int(counts.Collections), "articles": int(counts.Articles), "objects": 0}}
			return nil
		}
		start := int32((page - 1) * sitemapPageSize)
		stamp := func(t time.Time) *string {
			v := t.UTC().Format(time.RFC3339)
			return &v
		}
		entries = []storeapi.SitemapEntry{}
		switch kind {
		case "products":
			rows := products
			ids := make([]int64, len(rows))
			for i, row := range rows {
				ids[i] = row.ID
			}
			texts, err := s.translations("product", ids)
			if err != nil {
				return err
			}
			for _, row := range rows {
				entries = append(entries, storeapi.SitemapEntry{URL: s.sel.Prefix + data.ProductPath(pick(texts[row.ID]["slug"], row.Slug)), UpdatedAt: stamp(row.UpdatedAt)})
			}
		case "collections":
			rows, err := s.q.NativeSitemapCollections(ctx, sqlc.NativeSitemapCollectionsParams{StartAt: start, PageSize: sitemapPageSize})
			if err != nil {
				return err
			}
			ids := make([]int64, len(rows))
			for i, row := range rows {
				ids[i] = row.ID
			}
			texts, err := s.translations("merqa_collection", ids)
			if err != nil {
				return err
			}
			for _, row := range rows {
				if row.Slug != "" {
					entries = append(entries, storeapi.SitemapEntry{URL: s.sel.Prefix + data.CollectionPath(pick(texts[row.ID]["slug"], row.Slug)), UpdatedAt: stamp(row.UpdatedAt)})
				}
			}
		case "pages", "articles":
			kinds := []string{"page"}
			if kind == "articles" {
				kinds = []string{"article", "blog"}
			} else if page == 1 {
				entries = append(entries, storeapi.SitemapEntry{URL: s.sel.Prefix + "/"})
			}
			if kind == "pages" && page > 1 {
				start-- // the home page took the first page's first slot
			}
			size := int32(sitemapPageSize)
			if kind == "pages" && page == 1 {
				size--
			}
			rows, err := s.q.NativeSitemapContent(ctx, sqlc.NativeSitemapContentParams{Kinds: kinds, StartAt: start, PageSize: size})
			if err != nil {
				return err
			}
			ids := make([]int64, 0, len(rows))
			objectType := "page"
			if kind == "articles" {
				objectType = "post"
			}
			for _, row := range rows {
				ids = append(ids, row.ID)
				if row.BlogID > 0 {
					ids = append(ids, row.BlogID)
				}
			}
			texts, err := s.translations(objectType, ids)
			if err != nil {
				return err
			}
			for _, row := range rows {
				slug := pick(texts[row.ID]["slug"], row.Slug)
				if slug == "" {
					continue
				}
				var path string
				switch row.Kind {
				case "page":
					path = data.PagePath(slug)
				case "blog":
					path = data.BlogPath(slug)
				case "article":
					path = data.ArticlePath(pick(texts[row.BlogID]["slug"], row.BlogSlug), slug)
				}
				entries = append(entries, storeapi.SitemapEntry{URL: s.sel.Prefix + path, UpdatedAt: stamp(row.UpdatedAt)})
			}
		default:
			return storeapi.NotFound("No such sitemap page.")
		}
		if len(entries) == 0 {
			return storeapi.NotFound("No such sitemap page.")
		}
		return nil
	})
	return summary, entries, err
}

// Reviews lists a visible product's approved reviews.
func (r Reader) Reviews(ctx context.Context, store uuid.UUID, filter reviews.Filter) (model.List, error) {
	var list model.List
	if filter.ProductID < 1 {
		return list, ErrUnavailable
	}
	err := r.read(ctx, store, data.Context{}, func(s *snapshot) error {
		rows, err := s.q.NativeProducts(ctx, sqlc.NativeProductsParams{Ids: []int64{filter.ProductID}, Slugs: []string{}})
		if err != nil {
			return err
		}
		if len(rows) != 1 {
			return storeapi.NotFound("No such product.")
		}
		list, err = reviews.ListSnapshot(ctx, s.q, r.UGCHost, reviews.PublicProduct{Store: store, ID: filter.ProductID, Name: rows[0].Title, ReviewsAllowed: true}, filter)
		return err
	})
	return list, err
}
