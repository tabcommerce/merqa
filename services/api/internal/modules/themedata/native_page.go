package themedata

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/domain/reviews"
	"tabcommerce.io/domain/storefront/customgraph"
	"tabcommerce.io/domain/storefront/data"
)

// page fills one storefront page's data. A route without a resource answers found=false; redirects of moved
// or renamed resources and hreflang alternates belong to the Storefront and are not part of this projection.
func (v *view) page(in data.PageDataRequest, out *data.PageData) error {
	out.Shop = v.shopData()
	out.Alternates = []data.Alternate{}
	out.Route.Kind, out.Route.Found = in.Route.Kind, true
	if err := v.route(in, out); err != nil {
		return err
	}
	if err := v.resources(in, out); err != nil {
		return err
	}
	// Custom Data: the open fields of every product shown, and the theme's declared plan, as the Storefront builds them.
	var err error
	out.CustomData, err = customgraph.Build(graphSource{v}, out, in.DataPlan)
	return err
}

func fill(c *data.Collection, res *data.ProductQueryResult) {
	c.Products, c.Facets, c.Page, c.Pages, c.ProductCount = res.Products, res.Facets, res.Page, res.Pages, res.Total
	c.FiltersUnavailableReason = res.FiltersUnavailableReason
	c.FiltersAvailable, c.ResultsLimited, c.ResultsLimit = res.FiltersAvailable, res.ResultsLimited, res.ResultsLimit
}

func (v *view) route(in data.PageDataRequest, out *data.PageData) error {
	query := data.ProductQuery{}
	if in.Query != nil {
		query = *in.Query
	}
	query.Page, query.PerPage = max(in.Route.Page, 1), in.PerPage
	switch in.Route.Kind {
	case "product":
		items, err := v.products(nil, []string{in.Route.Path})
		if err != nil {
			return err
		}
		if len(items) == 0 {
			out.Route.Found = false
			return nil
		}
		p := items[0]
		id, _ := strconv.ParseInt(p.ID, 10, 64)
		list, err := v.reviews(id, p.Title, data.ReviewRequest{ProductID: id})
		if err != nil {
			return err
		}
		p.Reviews = productReviews(list)
		if p.Related, err = v.related(id, p.Collections); err != nil {
			return err
		}
		out.Product = &p
	case "shop":
		res, err := v.query(listing{}, query)
		if err != nil {
			return err
		}
		c := data.Collection{Slug: "all", URL: v.sel.Prefix + data.CollectionPath("all"), Title: "Products", SEOTitle: "Products"}
		fill(&c, res)
		out.Collection = &c
	case "collection":
		found, err := v.collections(nil, []string{in.Route.Path})
		if err != nil {
			return err
		}
		if len(found) == 0 {
			out.Route.Found = false
			return nil
		}
		c := found[0]
		id, _ := strconv.ParseInt(c.ID, 10, 64)
		res, err := v.query(listing{collection: id}, query)
		if err != nil {
			return err
		}
		fill(&c, res)
		out.Collection = &c
	case "page":
		return v.contentRoute(in, out)
	case "metaobject":
		return v.objectPage(in, out)
	}
	return nil
}

// contentRoute uses the same qualified paths as the storefront.
func (v *view) contentRoute(in data.PageDataRequest, out *data.PageData) error {
	kind, parent, handle := data.ContentPath(in.Route.Path)
	if kind == "" {
		out.Route.Found = false
		return nil
	}
	if kind != "article" {
		rows, err := v.q.ThemeDataContent(v.ctx, sqlc.ThemeDataContentParams{Ids: []int64{}, Slug: handle, Kinds: []string{kind}})
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			out.Route.Found = false
			return nil
		}
		if rows[0].Kind == "blog" {
			blog, err := v.blog(rows[0], in.Route.Page, in.PerPage)
			out.Route.Kind, out.Blog = "blog", &blog
			return err
		}
		page := v.contentPage(rows[0])
		out.Page = &page
		return nil
	}
	rows, err := v.q.ThemeDataContent(v.ctx, sqlc.ThemeDataContentParams{Ids: []int64{}, Slug: handle, Kinds: []string{"article"}})
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.BlogSlug != parent {
			continue // an article of another blog, or of an unpublished one
		}
		article := v.article(row.ID, row.BlogSlug, row.Slug, row.Title, row.Excerpt, row.BodyHtml, row.AuthorName, row.Image, row.SeoTitle, row.SeoDescription, row.TemplateSuffix, row.PublishedAt.Time)
		blog := data.Blog{ID: strconv.FormatInt(row.BlogID, 10), Slug: row.BlogSlug, URL: v.sel.Prefix + data.BlogPath(row.BlogSlug), Title: row.BlogTitle, Articles: []data.Article{}, Page: 1, Pages: 1}
		out.Route.Kind, out.Article, out.Blog = "article", &article, &blog
		return nil
	}
	out.Route.Found = false
	return nil
}

// related lists up to four other products of the product's first collection.
func (v *view) related(id int64, collections []data.CollectionRef) ([]data.Product, error) {
	if len(collections) == 0 {
		return []data.Product{}, nil
	}
	collection, _ := strconv.ParseInt(collections[0].ID, 10, 64)
	ids, err := v.catalog.Q.RelatedIDs(v.ctx, v.catalog.Market, collection, id)
	if err != nil {
		return nil, err
	}
	items, err := v.products(ids, nil)
	if err != nil {
		return nil, err
	}
	return ordered(items, ids), nil
}

// resources loads what the theme references beside the route's own resource.
func (v *view) resources(in data.PageDataRequest, out *data.PageData) error {
	ids := map[string][]int64{}
	for _, ref := range in.Refs {
		if id, err := strconv.ParseInt(ref.ID, 10, 64); err == nil && id > 0 {
			ids[ref.Kind] = append(ids[ref.Kind], id)
		}
	}
	var err error
	res := &out.Resources
	if res.Products, err = v.products(ids["product"], nil); err != nil {
		return err
	}
	res.Products = ordered(res.Products, ids["product"])
	if res.Collections, err = v.collections(ids["collection"], nil); err != nil {
		return err
	}
	if in.CollectionProducts > 0 {
		for i := range res.Collections {
			id, _ := strconv.ParseInt(res.Collections[i].ID, 10, 64)
			listed, err := v.query(listing{collection: id}, data.ProductQuery{PerPage: in.CollectionProducts})
			if err != nil {
				return err
			}
			res.Collections[i].Products = listed.Products
		}
	}
	res.Pages, res.Blogs = []data.Page{}, []data.Blog{}
	if content := append(append([]int64{}, ids["page"]...), ids["blog"]...); len(content) > 0 {
		rows, err := v.q.ThemeDataContent(v.ctx, sqlc.ThemeDataContentParams{Ids: content, Kinds: []string{}})
		if err != nil {
			return err
		}
		for _, row := range rows {
			switch row.Kind {
			case "page":
				res.Pages = append(res.Pages, v.contentPage(row))
			case "blog":
				blog, err := v.blog(row, 1, in.PerPage)
				if err != nil {
					return err
				}
				res.Blogs = append(res.Blogs, blog)
			}
		}
	}
	if res.Menus, err = v.menus(ids["menu"]); err != nil {
		return err
	}
	res.Images, err = v.images(ids["image"])
	return err
}

func (v *view) contentPage(r sqlc.ThemeDataContentRow) data.Page {
	return data.Page{ID: strconv.FormatInt(r.ID, 10), Slug: r.Slug, URL: v.sel.Prefix + data.PagePath(r.Slug), Title: r.Title, ContentHTML: r.BodyHtml,
		SEOTitle: pick(r.SeoTitle, r.Title), SEODescription: r.SeoDescription, TemplateSuffix: r.TemplateSuffix}
}

func (v *view) article(id int64, blogSlug, slug, title, excerpt, body, author string, img []byte, seoTitle, seoDescription, suffix string, published time.Time) data.Article {
	return data.Article{ID: strconv.FormatInt(id, 10), Slug: slug, URL: v.sel.Prefix + data.ArticlePath(blogSlug, slug), Title: title, Excerpt: excerpt,
		ContentHTML: body, PublishedAt: published.UTC().Format(time.RFC3339), Author: author, Image: decodeImage(img).public(),
		SEOTitle: pick(seoTitle, title), SEODescription: seoDescription, TemplateSuffix: suffix}
}

// blog is a blog with one page of its articles, newest first.
func (v *view) blog(r sqlc.ThemeDataContentRow, page, size int) (data.Blog, error) {
	out := data.Blog{ID: strconv.FormatInt(r.ID, 10), Slug: r.Slug, URL: v.sel.Prefix + data.BlogPath(r.Slug), Title: r.Title, Articles: []data.Article{}, Page: max(page, 1),
		SEOTitle: pick(r.SeoTitle, r.Title), SEODescription: r.SeoDescription, TemplateSuffix: r.TemplateSuffix}
	if size <= 0 {
		size = 12
	}
	size = min(size, maxPageSize)
	rows, err := v.q.ThemeDataBlogArticles(v.ctx, sqlc.ThemeDataBlogArticlesParams{BlogID: r.ID, PageSize: int32(size), StartAt: int32((out.Page - 1) * size)})
	if err != nil {
		return out, err
	}
	for _, a := range rows {
		out.ArticleCount = int(a.Total)
		out.Articles = append(out.Articles, v.article(a.ID, r.Slug, a.Slug, a.Title, a.Excerpt, a.BodyHtml, a.AuthorName, a.Image, a.SeoTitle, a.SeoDescription, a.TemplateSuffix, a.PublishedAt.Time))
	}
	out.Pages = (out.ArticleCount + size - 1) / size
	return out, nil
}

// collections reads storefront-visible collections by id or slug, without their products.
func (v *view) collections(ids []int64, slugs []string) ([]data.Collection, error) {
	if len(ids) == 0 && len(slugs) == 0 {
		return []data.Collection{}, nil
	}
	if ids == nil {
		ids = []int64{}
	}
	if slugs == nil {
		slugs = []string{}
	}
	rows, err := v.q.ThemeDataCollections(v.ctx, sqlc.ThemeDataCollectionsParams{Ids: ids, Slugs: slugs})
	if err != nil {
		return nil, err
	}
	out := make([]data.Collection, 0, len(rows))
	for _, r := range rows {
		out = append(out, data.Collection{ID: strconv.FormatInt(r.ID, 10), Slug: r.Slug, URL: v.sel.Prefix + data.CollectionPath(r.Slug), Title: r.Title, DescriptionHTML: r.Description,
			SEOTitle: pick(r.SeoTitle, r.Title), SEODescription: r.SeoDescription, Image: decodeImage(r.Image).public(), ProductCount: int(r.ProductCount),
			TemplateSuffix: r.TemplateSuffix, Products: []data.Product{}, Facets: []data.Facet{}, Page: 1, Pages: 1, FiltersAvailable: true})
	}
	return out, nil
}

// menuItem is one stored navigation item: a link to a catalog or content object by identity, a built-in
// page, or a plain URL. The Admin stores a flat list whose items name their parent by key and their link as
// kind; the Storefront also reads a nested list whose items carry type and items. Both are read here.
type menuItem struct {
	Title     string     `json:"title"`
	Type      string     `json:"type"`
	Kind      string     `json:"kind"`
	Key       string     `json:"key"`
	ParentKey string     `json:"parent_key"`
	Resource  int64      `json:"resource_id"`
	URL       string     `json:"url"`
	Items     []menuItem `json:"items"`
}

// menuTree decodes stored items into a tree: a flat list is nested under each item's parent key, in order.
// An item whose parent is not in the list stays at the top.
func menuTree(raw []byte) []menuItem {
	var flat []menuItem
	_ = json.Unmarshal(raw, &flat)
	known := map[string]bool{}
	for i := range flat {
		flat[i].Type = pick(flat[i].Type, flat[i].Kind)
		if flat[i].Key != "" {
			known[flat[i].Key] = true
		}
	}
	children := map[string][]menuItem{}
	var top []menuItem
	for _, item := range flat {
		if item.ParentKey != "" && item.ParentKey != item.Key && known[item.ParentKey] {
			children[item.ParentKey] = append(children[item.ParentKey], item)
		} else {
			top = append(top, item)
		}
	}
	if len(children) == 0 {
		return flat
	}
	var nest func([]menuItem, int) []menuItem
	nest = func(items []menuItem, depth int) []menuItem {
		for i := range items {
			if depth < 3 {
				items[i].Items = nest(children[items[i].Key], depth+1)
			}
		}
		return items
	}
	return nest(top, 1)
}

func walkMenu(items []menuItem, depth int, f func(menuItem)) {
	if depth > 3 {
		return
	}
	for _, item := range items {
		f(item)
		walkMenu(item.Items, depth+1, f)
	}
}

// menus reads navigation menus by id and resolves every item to a public URL. An item whose target is gone
// or hidden is left out with everything below it.
func (v *view) menus(ids []int64) ([]data.Menu, error) {
	if len(ids) == 0 {
		return []data.Menu{}, nil
	}
	rows, err := v.q.ThemeDataMenus(v.ctx, ids)
	if err != nil {
		return nil, err
	}
	trees := make([][]menuItem, len(rows))
	args := sqlc.ThemeDataMenuTargetsParams{ProductIds: []int64{}, CollectionIds: []int64{}, ContentIds: []int64{}}
	for i, r := range rows {
		trees[i] = menuTree(r.Items)
		walkMenu(trees[i], 1, func(item menuItem) {
			switch item.Type {
			case "product":
				args.ProductIds = append(args.ProductIds, item.Resource)
			case "collection":
				args.CollectionIds = append(args.CollectionIds, item.Resource)
			case "page", "blog", "article":
				args.ContentIds = append(args.ContentIds, item.Resource)
			}
		})
	}
	targets := map[string]string{}
	if len(args.ProductIds)+len(args.CollectionIds)+len(args.ContentIds) > 0 {
		found, err := v.q.ThemeDataMenuTargets(v.ctx, args)
		if err != nil {
			return nil, err
		}
		for _, t := range found {
			key := t.Kind + ":" + strconv.FormatInt(t.ID, 10)
			switch t.Kind {
			case "product":
				targets[key] = v.sel.Prefix + data.ProductPath(t.Slug)
			case "collection":
				targets[key] = v.sel.Prefix + data.CollectionPath(t.Slug)
			case "blog":
				targets[key] = v.sel.Prefix + data.BlogPath(t.Slug)
			case "page":
				targets[key] = v.sel.Prefix + data.PagePath(t.Slug)
			case "article":
				if t.ParentSlug != "" {
					targets[key] = v.sel.Prefix + data.ArticlePath(t.ParentSlug, t.Slug)
				}
			}
		}
	}
	var public func([]menuItem, int) []data.MenuItem
	public = func(items []menuItem, depth int) []data.MenuItem {
		out := []data.MenuItem{}
		if depth > 3 {
			return out
		}
		for _, item := range items {
			link := ""
			switch item.Type {
			case "product", "collection", "page", "blog", "article":
				link = targets[item.Type+":"+strconv.FormatInt(item.Resource, 10)]
			case "home":
				link = v.sel.Prefix + "/"
			case "shop", "catalog":
				link = v.sel.Prefix + "/collections/all"
			case "search":
				link = v.sel.Prefix + "/search"
			default:
				link = v.menuLink(item.URL)
			}
			if link == "" {
				continue
			}
			out = append(out, data.MenuItem{Title: item.Title, URL: link, Items: public(item.Items, depth+1)})
		}
		return out
	}
	out := make([]data.Menu, len(rows))
	for i, r := range rows {
		out[i] = data.Menu{ID: strconv.FormatInt(r.ID, 10), Handle: r.Handle, Title: r.Title, Items: public(trees[i], 1)}
	}
	return out, nil
}

// menuLink admits a merchant's plain link: a site path (given the market's prefix), an http(s) URL, or a
// mail or phone link.
func (v *view) menuLink(raw string) string {
	if raw == "" || strings.ContainsAny(raw, "\\\r\n\t <>\"'") || strings.HasPrefix(raw, "//") {
		return ""
	}
	if strings.HasPrefix(raw, "/") {
		return v.sel.Prefix + raw
	}
	if strings.HasPrefix(raw, "#") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return ""
	}
	switch u.Scheme {
	case "http", "https":
		if u.Host == "" {
			return ""
		}
		return raw
	case "mailto", "tel":
		return raw
	}
	return ""
}

// images reads uploaded media files by id.
func (v *view) images(ids []int64) ([]data.Image, error) {
	if len(ids) == 0 {
		return []data.Image{}, nil
	}
	rows, err := v.q.ThemeDataMedia(v.ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]data.Image, 0, len(rows))
	for _, r := range rows {
		if r.Url != "" {
			out = append(out, data.Image{ID: strconv.FormatInt(r.ID, 10), Src: r.Url, Alt: r.AltText, Width: int(r.Width), Height: int(r.Height), Sizes: []data.ImageSize{}})
		}
	}
	return out, nil
}

func emptyReviews(page int, allowed bool) reviews.List {
	return reviews.List{Page: page, Items: []reviews.Review{}, ReviewsAllowed: allowed, RatingCounts: map[string]int{"1": 0, "2": 0, "3": 0, "4": 0, "5": 0}}
}

// reviews is one page (ten) of a visible product's approved reviews under the store's own review source.
func (v *view) reviews(product int64, name string, in data.ReviewRequest) (reviews.List, error) {
	out := emptyReviews(max(in.Page, 1), true)
	if in.MediaOnly {
		return out, nil // this projection lists no review media
	}
	r, err := v.q.ThemeDataReviews(v.ctx, sqlc.ThemeDataReviewsParams{SourceID: nativesource.ID(v.store), ProductID: product, Stars: int16(in.Rating), StartAt: int32((out.Page - 1) * 10)})
	if err != nil {
		return reviews.List{}, err
	}
	if err = json.Unmarshal(r.RatingCounts, &out.RatingCounts); err != nil {
		return reviews.List{}, err
	}
	var sum, n int
	for stars := 1; stars <= 5; stars++ {
		count := out.RatingCounts[strconv.Itoa(stars)]
		n += count
		sum += stars * count
	}
	if n > 0 {
		out.Average = float64(sum) / float64(n)
	}
	if err = json.Unmarshal(r.Items, &out.Items); err != nil {
		return reviews.List{}, err
	}
	for i := range out.Items {
		out.Items[i].ProductName = name
		out.Items[i].Media = []reviews.Media{}
		if out.Items[i].Replies == nil {
			out.Items[i].Replies = []reviews.Reply{}
		}
	}
	out.Total = int(r.Total)
	out.Pages = (out.Total + 9) / 10
	return out, nil
}

func productReviews(list reviews.List) *data.ProductReviews {
	out := &data.ProductReviews{Average: list.Average, Total: list.Total, Page: list.Page, Pages: list.Pages, RatingCounts: list.RatingCounts, Allowed: list.ReviewsAllowed, Items: []data.ProductReview{}}
	for _, n := range list.RatingCounts {
		out.Count += n
	}
	for _, r := range list.Items {
		item := data.ProductReview{ID: r.ID, ProductID: r.ProductID, ProductName: r.ProductName, Reviewer: r.Reviewer, Title: r.Title, Text: r.Text, Rating: r.Rating,
			Verified: r.Verified, CreatedAt: r.CreatedAt, Media: []data.ProductReviewMedia{}, Replies: []data.ProductReviewReply{}}
		for _, reply := range r.Replies {
			item.Replies = append(item.Replies, data.ProductReviewReply{ID: reply.ID, Reviewer: reply.Reviewer, Text: reply.Text})
		}
		out.Items = append(out.Items, item)
	}
	return out
}
