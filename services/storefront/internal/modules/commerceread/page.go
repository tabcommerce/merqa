package commerceread

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/domain/storefront/customgraph"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/modules/reviews"
	"tabcommerce.io/storefront/internal/modules/seo"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

// Page answers one storefront page's data in the selected market language:
// the route's own resource and every resource the theme references.
func (r Reader) Page(ctx context.Context, store uuid.UUID, mc data.Context, in data.PageDataRequest) (*data.PageData, error) {
	if in.Query != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	// Ordinary catalog snapshots participate in CDN invalidation. Custom data
	// visibility and preview grants must be resolved on every request.
	out := &data.PageData{Live: in.DataPlan != nil || in.Route.Kind == "metaobject" || in.PreviewGrant != "" || in.PreviewTheme != ""}
	err := r.read(ctx, store, mc, func(s *snapshot) error {
		deadline, err := s.q.NativeAvailabilityDeadline(ctx)
		if err != nil {
			return err
		}
		out.PriceValidUntil = deadline
		out.Shop = s.shopData()
		if err := s.loadPolicies(&out.Shop); err != nil {
			return err
		}
		if in.Checkout {
			if err := s.checkoutWords(out); err != nil {
				return err
			}
		}
		policy, err := s.q.CatalogStock().ShippingPolicy(ctx, s.rows)
		if err != nil {
			return err
		}
		policy.Money = s.market.Money
		out.Shop.FreeShippingThreshold, err = policy.FreeShippingThreshold(s.market.ID)
		if err != nil {
			return err
		}
		out.Alternates = []data.Alternate{}
		out.Route.Kind, out.Route.Found = in.Route.Kind, true
		if err := s.route(r, in, out); err != nil {
			return err
		}
		if err := s.resources(in, out); err != nil {
			return err
		}
		// Custom Data: the open fields of every product shown, and the theme's declared plan.
		out.CustomData, err = customgraph.Build(graphSource{s}, out, in.DataPlan)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// routeSource retains the stored slug and all published variant IDs for
// the route only. A target market can list different variants.
type routeSource struct {
	slug     string
	variants []int64
}

func (s *snapshot) alternates(resource seo.CatalogResource, variants []int64) ([]data.Alternate, error) {
	parents := make(map[string]string, len(s.dir.Markets))
	for _, m := range s.dir.Markets {
		parents[m.ID] = m.ParentID
	}
	visible := make(map[string]int, len(parents))
	for _, m := range s.dir.Markets {
		if resource.Type == "product" && m.ID != s.sel.Market.ID {
			allowed, err := s.market.ListsAny(m.ID, resource.ID, variants)
			if err != nil {
				return nil, err
			}
			if !allowed {
				continue
			}
		}
		// Descendants win over ancestors for the same language and country.
		depth := 0
		for id := m.ParentID; id != "" && depth < len(parents); id = parents[id] {
			depth++
		}
		visible[m.ID] = -depth
	}
	return seo.ReadCatalogAlternates(s.ctx, s.q, s.store, resource, s.dir, visible)
}

// bySlug finds the object a slug of the selected market language names: a
// translated slug first, else the store's own.
func (s *snapshot) bySlug(kind, slug string) (int64, error) {
	if s.sel.Market.ID == "" && s.sel.Locale == "" {
		return 0, nil
	}
	id, err := s.q.FindTranslatedSlug(s.ctx, sqlc.FindTranslatedSlugParams{ObjectType: kind, Value: slug, MarketID: s.sel.Market.ID, Locale: s.sel.Locale})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

func (s *snapshot) route(r Reader, in data.PageDataRequest, out *data.PageData) error {
	query := data.ProductQuery{}
	if in.Query != nil {
		query = *in.Query
	}
	query.Page, query.PerPage = max(in.Route.Page, 1), in.PerPage
	switch in.Route.Kind {
	case "missing":
		return s.missing(in, out)
	case "index":
		links, err := s.alternates(seo.CatalogResource{Path: "/"}, nil)
		out.Alternates = links
		return err
	case "product":
		var source routeSource
		var items []data.Product
		id, err := s.bySlug("product", in.Route.Path)
		if err != nil {
			return err
		}
		if id > 0 {
			items, err = s.loadProducts([]int64{id}, nil, &source)
		} else {
			items, err = s.loadProducts(nil, []string{in.Route.Path}, &source)
		}
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return s.missing(in, out)
		}
		p := items[0]
		if p.Slug != in.Route.Path {
			out.Route.Redirect = p.URL
			return nil
		}
		pid, _ := strconv.ParseInt(p.ID, 10, 64)
		list, err := reviews.ListSnapshot(s.ctx, s.q, r.UGCHost, reviews.PublicProduct{Store: s.store, ID: pid, Name: p.Title, ReviewsAllowed: true}, reviews.Filter{ProductID: pid})
		if err != nil {
			return err
		}
		p.Reviews = productReviews(list)
		if p.Related, err = s.related(pid, p.Collections); err != nil {
			return err
		}
		out.Product = &p
		out.Alternates, err = s.alternates(seo.CatalogResource{Type: "product", ID: pid, Path: data.ProductPath(source.slug)}, source.variants)
		return err
	case "shop", "search":
		res, err := s.query(listing{}, query)
		if err != nil {
			return err
		}
		c := data.Collection{Slug: "all", URL: s.sel.Prefix + data.CollectionPath("all"), Title: "Products", SEOTitle: "Products"}
		if in.Route.Kind == "search" {
			c = data.Collection{Slug: "search", URL: s.sel.Prefix + "/search", Title: "Search", SEOTitle: "Search"}
		}
		fill(&c, res)
		out.Collection = &c
		if in.Route.Kind == "shop" {
			out.Alternates, err = s.alternates(seo.CatalogResource{Path: "/collections/all"}, nil)
		}
		return err
	case "collection":
		var source routeSource
		var found []data.Collection
		id, err := s.bySlug("merqa_collection", in.Route.Path)
		if err != nil {
			return err
		}
		if id > 0 {
			found, err = s.loadCollections([]int64{id}, nil, &source)
		} else {
			found, err = s.loadCollections(nil, []string{in.Route.Path}, &source)
		}
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return s.missing(in, out)
		}
		c := found[0]
		if c.Slug != in.Route.Path {
			out.Route.Redirect = c.URL
			return nil
		}
		cid, _ := strconv.ParseInt(c.ID, 10, 64)
		res, err := s.query(listing{collection: cid}, query)
		if err != nil {
			return err
		}
		fill(&c, res)
		out.Collection = &c
		out.Alternates, err = s.alternates(seo.CatalogResource{Type: "merqa_collection", ID: cid, Path: data.CollectionPath(source.slug)}, nil)
		return err
	case "page":
		return s.contentRoute(in, out)
	case "metaobject":
		typ, handle, ok := strings.Cut(in.Route.Path, "/")
		if !ok {
			return s.missing(in, out)
		}
		entry, err := s.q.PublicMetaobjectByHandle(s.ctx, sqlc.PublicMetaobjectByHandleParams{Type: typ, Handle: handle})
		if errors.Is(err, pgx.ErrNoRows) {
			return s.missing(in, out)
		}
		if err != nil {
			return err
		}
		// v2's base display name is the handle; only selected public fields reach Liquid (the graph).
		out.Metaobject = &data.MetaobjectPage{ID: strconv.FormatInt(entry.ID, 10), Type: typ, Handle: handle, Title: handle, URL: s.sel.Prefix + objectPath(typ, handle)}
		out.Alternates, err = s.alternates(seo.CatalogResource{Path: objectPath(typ, handle)}, nil)
		return err
	}
	return nil
}

// contentRoute resolves pages under /pages and blogs and their articles under /blogs.
func (s *snapshot) contentRoute(in data.PageDataRequest, out *data.PageData) error {
	kind, parent, handle := data.ContentPath(in.Route.Path)
	if kind == "" {
		return s.missing(in, out)
	}
	id, err := s.bySlug(kind, handle)
	if err != nil {
		return err
	}
	var ids []int64
	slug := handle
	if id > 0 {
		ids, slug = []int64{id}, ""
	}
	rows, texts, err := s.content(ids, slug, []string{kind})
	if err != nil {
		return err
	}
	if len(rows) == 0 || rows[0].Kind != kind {
		return s.missing(in, out)
	}
	if kind != "article" {
		row := rows[0]
		if row.Kind == "blog" {
			blog, err := s.blog(row, texts[row.ID], in.Route.Page, in.PerPage)
			if err != nil {
				return err
			}
			if blog.Slug != handle {
				out.Route.Redirect = blog.URL
				return nil
			}
			out.Route.Kind, out.Blog = "blog", &blog
			out.Alternates, err = s.alternates(seo.CatalogResource{Type: "post", ID: row.ID, Path: data.BlogPath(row.Slug)}, nil)
			return err
		}
		page := s.page(row, texts[row.ID])
		if page.Slug != handle {
			out.Route.Redirect = page.URL
			return nil
		}
		out.Page = &page
		out.Alternates, err = s.alternates(seo.CatalogResource{Type: "page", ID: row.ID, Path: data.PagePath(row.Slug)}, nil)
		return err
	}
	for _, row := range rows {
		if row.Kind != "article" || row.BlogSlug == "" {
			continue
		}
		blogs, blogTexts, err := s.content([]int64{row.BlogID}, "", nil)
		if err != nil {
			return err
		}
		if len(blogs) != 1 || blogs[0].Kind != "blog" {
			continue
		}
		blogSlug := pick(blogTexts[row.BlogID]["slug"], blogs[0].Slug)
		article := s.article(row.ID, blogSlug, row.Slug, row.Title, row.Excerpt, row.BodyHtml, row.AuthorName, row.Image, row.SeoTitle, row.SeoDescription, row.TemplateSuffix, row.PublishedAt.Time, texts[row.ID])
		if article.Slug != handle || blogSlug != parent {
			if blogs[0].Slug != parent && blogSlug != parent {
				continue // an article of another blog
			}
			out.Route.Redirect = article.URL
			return nil
		}
		blog := data.Blog{ID: strconv.FormatInt(row.BlogID, 10), Slug: blogSlug, URL: s.sel.Prefix + data.BlogPath(blogSlug), Title: pick(blogTexts[row.BlogID]["title"], blogs[0].Title), Articles: []data.Article{}, Page: 1, Pages: 1}
		out.Route.Kind, out.Article, out.Blog = "article", &article, &blog
		out.Alternates, err = s.alternates(seo.CatalogResource{Type: "post", ID: row.ID, BlogID: row.BlogID, Path: data.ArticlePath(blogs[0].Slug, row.Slug)}, nil)
		if err != nil {
			return err
		}
		return s.translateImageAlts([]*data.Image{article.Image})
	}
	return s.missing(in, out)
}

// missing answers a route without a resource: a merchant's redirect, the new
// home of a moved resource, or not found.
func (s *snapshot) missing(in data.PageDataRequest, out *data.PageData) error {
	out.Route.Found = false
	if in.RequestPath == "" || !strings.HasPrefix(in.RequestPath, "/") {
		return nil
	}
	target, err := seo.MissingRouteRedirect(s.ctx, s.q, s.store, in.RequestPath, s.sel.Prefix, func(kind string, id int64) (string, error) {
		switch kind {
		case "product":
			items, err := s.products([]int64{id}, nil)
			if err != nil || len(items) == 0 {
				return "", err
			}
			return strings.TrimPrefix(items[0].URL, s.sel.Prefix), nil
		case "merqa_collection":
			found, err := s.collections([]int64{id}, nil)
			if err != nil || len(found) == 0 {
				return "", err
			}
			return strings.TrimPrefix(found[0].URL, s.sel.Prefix), nil
		case "page", "post":
			rows, texts, err := s.content([]int64{id}, "", nil)
			if err != nil || len(rows) == 0 {
				return "", err
			}
			row := rows[0]
			slug := pick(texts[row.ID]["slug"], row.Slug)
			if row.Kind == "article" {
				if row.BlogSlug == "" {
					return "", nil
				}
				parents, err := s.translations("post", []int64{row.BlogID})
				if err != nil {
					return "", err
				}
				return data.ArticlePath(pick(parents[row.BlogID]["slug"], row.BlogSlug), slug), nil
			}
			if row.Kind == "blog" {
				return data.BlogPath(slug), nil
			}
			return data.PagePath(slug), nil
		}
		return "", nil
	})
	out.Route.Redirect = target
	return err
}

func fill(c *data.Collection, res *data.ProductQueryResult) {
	c.Products, c.Facets, c.Page, c.Pages, c.ProductCount = res.Products, res.Facets, res.Page, res.Pages, res.Total
	c.FiltersUnavailableReason = res.FiltersUnavailableReason
	c.FiltersAvailable, c.ResultsLimited, c.ResultsLimit = res.FiltersAvailable, res.ResultsLimited, res.ResultsLimit
}

// related lists up to four other products of the product's first collection.
func (s *snapshot) related(id int64, collections []data.CollectionRef) ([]data.Product, error) {
	if len(collections) == 0 {
		return []data.Product{}, nil
	}
	collection, _ := strconv.ParseInt(collections[0].ID, 10, 64)
	ids, err := s.discovery.RelatedIDs(s.ctx, s.market.Market, collection, id)
	if err != nil {
		return nil, err
	}
	items, err := s.products(ids, nil)
	if err != nil {
		return nil, err
	}
	return ordered(items, ids), nil
}

func productReviews(list model.List) *data.ProductReviews {
	out := &data.ProductReviews{Average: list.Average, Total: list.Total, Page: list.Page, Pages: list.Pages, RatingCounts: list.RatingCounts, Allowed: list.ReviewsAllowed, Items: []data.ProductReview{}}
	for _, n := range list.RatingCounts {
		out.Count += n
	}
	for _, r := range list.Items {
		item := data.ProductReview{ID: r.ID, ProductID: r.ProductID, ProductName: r.ProductName, Reviewer: r.Reviewer, Title: r.Title, Text: r.Text, Rating: r.Rating,
			Verified: r.Verified, CreatedAt: r.CreatedAt, Media: []data.ProductReviewMedia{}, Replies: []data.ProductReviewReply{}}
		for _, m := range r.Media {
			item.Media = append(item.Media, data.ProductReviewMedia(m))
		}
		for _, reply := range r.Replies {
			item.Replies = append(item.Replies, data.ProductReviewReply{ID: reply.ID, Reviewer: reply.Reviewer, Text: reply.Text})
		}
		out.Items = append(out.Items, item)
	}
	return out
}

// resources loads what the theme references beside the route's own resource.
func (s *snapshot) resources(in data.PageDataRequest, out *data.PageData) error {
	ids := map[string][]int64{}
	var handles []string
	for _, ref := range in.Refs {
		id, err := strconv.ParseInt(ref.ID, 10, 64)
		if err != nil || id < 1 {
			if ref.Kind == "menu" && ref.ID != "" {
				handles = append(handles, ref.ID)
			}
			continue
		}
		ids[ref.Kind] = append(ids[ref.Kind], id)
	}
	var err error
	res := &out.Resources
	if res.Products, err = s.products(ids["product"], nil); err != nil {
		return err
	}
	res.Products = ordered(res.Products, ids["product"])
	if res.Collections, err = s.collections(ids["collection"], nil); err != nil {
		return err
	}
	if in.CollectionProducts > 0 {
		for i := range res.Collections {
			cid, _ := strconv.ParseInt(res.Collections[i].ID, 10, 64)
			listed, err := s.query(listing{collection: cid}, data.ProductQuery{PerPage: in.CollectionProducts})
			if err != nil {
				return err
			}
			res.Collections[i].Products = listed.Products
		}
	}
	res.Pages, res.Blogs = []data.Page{}, []data.Blog{}
	if content := append(append([]int64{}, ids["page"]...), ids["blog"]...); len(content) > 0 {
		rows, texts, err := s.content(content, "", nil)
		if err != nil {
			return err
		}
		for _, row := range rows {
			switch row.Kind {
			case "page":
				res.Pages = append(res.Pages, s.page(row, texts[row.ID]))
			case "blog":
				blog, err := s.blog(row, texts[row.ID], 1, in.PerPage)
				if err != nil {
					return err
				}
				res.Blogs = append(res.Blogs, blog)
			}
		}
	}
	if res.Menus, err = s.menus(ids["menu"], handles); err != nil {
		return err
	}
	res.Images, err = s.images(ids["image"])
	return err
}
