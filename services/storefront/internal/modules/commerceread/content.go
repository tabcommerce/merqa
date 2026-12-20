package commerceread

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"tabcommerce.io/storefront/internal/modules/sites"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

// Store-wide policy assignments point to ordinary pages. Resolve them in the
// current market language, in footer order, without advertising unpublished pages.
func (s *snapshot) loadPolicies(shop *data.Shop) error {
	var settings struct {
		Policies map[string]string `json:"policies"`
	}
	if json.Unmarshal(s.shop.CheckoutSettings, &settings) != nil || len(settings.Policies) == 0 {
		return nil
	}
	var ids []int64
	var kinds []string
	for _, kind := range []string{"returns", "shipping", "privacy", "terms", "contact", "legal", "cancellation"} {
		id, err := strconv.ParseInt(settings.Policies[kind+"_page"], 10, 64)
		if err == nil && id > 0 {
			ids = append(ids, id)
			kinds = append(kinds, kind)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, texts, err := s.content(ids, "", nil)
	if err != nil {
		return err
	}
	for i, id := range ids {
		for _, row := range rows {
			if row.ID != id || row.Kind != "page" {
				continue
			}
			page := s.page(row, texts[id])
			if page.Slug != "" && page.Title != "" {
				shop.Policies = append(shop.Policies, data.Policy{Type: kinds[i], Title: page.Title, URL: page.URL, ContentHTML: page.ContentHTML})
			}
		}
	}
	return nil
}

// content reads published pages, blogs and articles by id, or by slug among kinds.
func (s *snapshot) content(ids []int64, slug string, kinds []string) ([]sqlc.NativeContentRow, map[int64]map[string]string, error) {
	if ids == nil {
		ids = []int64{}
	}
	if kinds == nil {
		kinds = []string{}
	}
	rows, err := s.q.NativeContent(s.ctx, sqlc.NativeContentParams{Ids: ids, Slug: slug, Kinds: kinds})
	if err != nil {
		return nil, nil, err
	}
	var pages, posts []int64
	for _, r := range rows {
		if r.Kind == "page" {
			pages = append(pages, r.ID)
		} else {
			posts = append(posts, r.ID)
		}
	}
	texts, err := s.translations("page", pages)
	if err != nil {
		return nil, nil, err
	}
	more, err := s.translations("post", posts)
	if err != nil {
		return nil, nil, err
	}
	for id, t := range more {
		texts[id] = t
	}
	return rows, texts, nil
}

func (s *snapshot) page(r sqlc.NativeContentRow, text map[string]string) data.Page {
	slug := pick(text["slug"], r.Slug)
	title := pick(text["title"], r.Title)
	seoTitle, desc := s.searchListing(text, title, r.SeoTitle, r.SeoDescription)
	return data.Page{ID: strconv.FormatInt(r.ID, 10), Slug: slug, URL: s.sel.Prefix + data.PagePath(slug), Title: title, ContentHTML: pick(text["content"], r.BodyHtml),
		SEOTitle: seoTitle, SEODescription: desc, TemplateSuffix: r.TemplateSuffix}
}

// image is a record's own picture, scoped to the preview that reads it.
func (s *snapshot) image(raw []byte) *data.Image {
	out := decodeImage(raw).public()
	if out != nil {
		out.Src = sites.MediaURL(s.ctx, out.Src)
	}
	return out
}

func (s *snapshot) article(id int64, blogSlug, slug, title, excerpt, body, author string, img []byte, seoTitle, seoDescription, suffix string, published time.Time, text map[string]string) data.Article {
	slug, title = pick(text["slug"], slug), pick(text["title"], title)
	seoTitle, seoDescription = s.searchListing(text, title, seoTitle, seoDescription)
	return data.Article{ID: strconv.FormatInt(id, 10), Slug: slug, URL: s.sel.Prefix + data.ArticlePath(blogSlug, slug), Title: title, Excerpt: pick(text["excerpt"], excerpt),
		ContentHTML: pick(text["content"], body), PublishedAt: published.UTC().Format(time.RFC3339), Author: author, Image: s.image(img),
		SEOTitle: seoTitle, SEODescription: seoDescription, TemplateSuffix: suffix}
}

// blog is a blog with one page of its articles, newest first.
func (s *snapshot) blog(r sqlc.NativeContentRow, text map[string]string, page, size int) (data.Blog, error) {
	slug, title := pick(text["slug"], r.Slug), pick(text["title"], r.Title)
	seoTitle, desc := s.searchListing(text, title, r.SeoTitle, r.SeoDescription)
	out := data.Blog{ID: strconv.FormatInt(r.ID, 10), Slug: slug, URL: s.sel.Prefix + data.BlogPath(slug), Title: title, Articles: []data.Article{}, Page: max(page, 1),
		SEOTitle: seoTitle, SEODescription: desc, TemplateSuffix: r.TemplateSuffix}
	if size <= 0 {
		size = 12
	}
	size = min(size, maxPageSize)
	rows, err := s.q.NativeBlogArticles(s.ctx, sqlc.NativeBlogArticlesParams{BlogID: r.ID, PageSize: int32(size), StartAt: int32((out.Page - 1) * size)})
	if err != nil {
		return out, err
	}
	ids := make([]int64, len(rows))
	for i, a := range rows {
		ids[i] = a.ID
	}
	texts, err := s.translations("post", ids)
	if err != nil {
		return out, err
	}
	for _, a := range rows {
		out.ArticleCount = int(a.Total)
		out.Articles = append(out.Articles, s.article(a.ID, slug, a.Slug, a.Title, a.Excerpt, a.BodyHtml, a.AuthorName, a.Image, a.SeoTitle, a.SeoDescription, a.TemplateSuffix, a.PublishedAt.Time, texts[a.ID]))
	}
	out.Pages = (out.ArticleCount + size - 1) / size
	var images []*data.Image
	for i := range out.Articles {
		images = append(images, out.Articles[i].Image)
	}
	return out, s.translateImageAlts(images)
}

// collections reads storefront-visible collections by id or slug.
func (s *snapshot) collections(ids []int64, slugs []string) ([]data.Collection, error) {
	return s.loadCollections(ids, slugs, nil)
}

func (s *snapshot) loadCollections(ids []int64, slugs []string, source *routeSource) ([]data.Collection, error) {
	if len(ids) == 0 && len(slugs) == 0 {
		return []data.Collection{}, nil
	}
	if ids == nil {
		ids = []int64{}
	}
	if slugs == nil {
		slugs = []string{}
	}
	rows, err := s.q.NativeCollections(s.ctx, sqlc.NativeCollectionsParams{Ids: ids, Slugs: slugs})
	if err != nil {
		return nil, err
	}
	found := make([]int64, len(rows))
	for i, r := range rows {
		found[i] = r.ID
	}
	texts, err := s.translations("merqa_collection", found)
	if err != nil {
		return nil, err
	}
	out := make([]data.Collection, 0, len(rows))
	for _, r := range rows {
		if source != nil {
			source.slug = r.Slug
		}
		text := texts[r.ID]
		slug, title := pick(text["slug"], r.Slug), pick(text["title"], r.Title)
		seoTitle, desc := s.searchListing(text, title, r.SeoTitle, r.SeoDescription)
		out = append(out, data.Collection{ID: strconv.FormatInt(r.ID, 10), Slug: slug, URL: s.sel.Prefix + data.CollectionPath(slug), Title: title, DescriptionHTML: pick(text["description"], r.Description),
			SEOTitle: seoTitle, SEODescription: desc, Image: s.image(r.Image), ProductCount: int(r.ProductCount),
			TemplateSuffix: r.TemplateSuffix, Products: []data.Product{}, Facets: []data.Facet{}, Page: 1, Pages: 1, FiltersAvailable: true})
	}
	var images []*data.Image
	for i := range out {
		images = append(images, out[i].Image)
	}
	return out, s.translateImageAlts(images)
}

// menuItem is one stored navigation item: a link to a catalog or content
// object by identity, a built-in page, or a plain URL.
type menuItem struct {
	Key       string     `json:"key"`
	ParentKey string     `json:"parent_key"`
	Kind      string     `json:"kind"`
	ID        int64      `json:"id"`
	Title     string     `json:"title"`
	Type      string     `json:"type"`
	Resource  int64      `json:"resource_id"`
	URL       string     `json:"url"`
	Items     []menuItem `json:"items"`
}

// Admin stores menu entries in display order, with children immediately after
// their parent. Resolve those keys before looking up targets and translations.
func menuTree(raw []byte) ([]menuItem, error) {
	var entries []menuItem
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	children := make(map[string][]int)
	for i, item := range entries {
		if item.ParentKey != "" {
			children[item.ParentKey] = append(children[item.ParentKey], i)
		}
	}
	// Children are complete before their parent copies them. Already-nested
	// items have no parent key and keep their original children.
	for i := len(entries) - 1; i >= 0; i-- {
		item := &entries[i]
		if item.Kind != "" {
			item.Type = item.Kind
		}
		for _, j := range children[item.Key] {
			item.Items = append(item.Items, entries[j])
		}
	}
	roots := entries[:0]
	for _, item := range entries {
		if item.ParentKey == "" {
			roots = append(roots, item)
		}
	}
	return roots, nil
}

func walkMenu(items []menuItem, depth int, f func(*menuItem)) {
	if depth > 3 {
		return
	}
	for i := range items {
		f(&items[i])
		walkMenu(items[i].Items, depth+1, f)
	}
}

// menus reads navigation menus by id or handle and resolves every item to a
// public URL of the selected market language. An item whose target is gone or
// hidden is left out with everything below it.
func (s *snapshot) menus(ids []int64, handles []string) ([]data.Menu, error) {
	if len(ids) == 0 && len(handles) == 0 {
		return []data.Menu{}, nil
	}
	if ids == nil {
		ids = []int64{}
	}
	if handles == nil {
		handles = []string{}
	}
	rows, err := s.q.NativeMenus(s.ctx, sqlc.NativeMenusParams{Ids: ids, Handles: handles})
	if err != nil {
		return nil, err
	}
	trees := make([][]menuItem, len(rows))
	args := sqlc.NativeMenuTargetsParams{ProductIds: []int64{}, CollectionIds: []int64{}, ContentIds: []int64{}}
	menuIDs := make([]int64, len(rows))
	for i, r := range rows {
		menuIDs[i] = r.ID
		trees[i], err = menuTree(r.Items)
		if err != nil {
			return nil, err
		}
		walkMenu(trees[i], 1, func(item *menuItem) {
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
		found, err := s.q.NativeMenuTargets(s.ctx, args)
		if err != nil {
			return nil, err
		}
		for _, t := range found {
			if t.ParentID > 0 {
				args.ContentIds = append(args.ContentIds, t.ParentID)
			}
		}
		slugs := map[string]map[int64]map[string]string{}
		for kind, list := range map[string][]int64{"product": args.ProductIds, "merqa_collection": args.CollectionIds, "page": args.ContentIds, "post": args.ContentIds} {
			if slugs[kind], err = s.translations(kind, list); err != nil {
				return nil, err
			}
		}
		for _, t := range found {
			key := t.Kind + ":" + strconv.FormatInt(t.ID, 10)
			switch t.Kind {
			case "product":
				targets[key] = s.sel.Prefix + data.ProductPath(pick(slugs["product"][t.ID]["slug"], t.Slug))
			case "collection":
				targets[key] = s.sel.Prefix + data.CollectionPath(pick(slugs["merqa_collection"][t.ID]["slug"], t.Slug))
			case "page":
				targets[key] = s.sel.Prefix + data.PagePath(pick(slugs["page"][t.ID]["slug"], t.Slug))
			case "blog":
				targets[key] = s.sel.Prefix + data.BlogPath(pick(slugs["post"][t.ID]["slug"], t.Slug))
			case "article":
				if t.ParentSlug != "" {
					targets[key] = s.sel.Prefix + data.ArticlePath(pick(slugs["post"][t.ParentID]["slug"], t.ParentSlug), pick(slugs["post"][t.ID]["slug"], t.Slug))
				}
			}
		}
	}
	titles, err := s.childTitles("menu_item", menuIDs)
	if err != nil {
		return nil, err
	}
	var public func([]menuItem, int, map[childKey]string) []data.MenuItem
	public = func(items []menuItem, depth int, labels map[childKey]string) []data.MenuItem {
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
				link = s.sel.Prefix + "/"
			case "shop", "catalog":
				link = s.sel.Prefix + "/collections/all"
			case "search":
				link = s.sel.Prefix + "/search"
			default:
				link = s.menuLink(item.URL)
			}
			if link == "" {
				continue
			}
			key := "key:" + item.Key
			if item.ID > 0 {
				key = "id:" + strconv.FormatInt(item.ID, 10)
			}
			out = append(out, data.MenuItem{Title: pick(labels[childKey{value: key}], item.Title), URL: link, Items: public(item.Items, depth+1, labels)})
		}
		return out
	}
	out := make([]data.Menu, len(rows))
	for i, r := range rows {
		out[i] = data.Menu{ID: strconv.FormatInt(r.ID, 10), Handle: r.Handle, Title: r.Title, Items: public(trees[i], 1, titles[r.ID])}
	}
	return out, nil
}

// menuLink admits a merchant's plain link: a site path (given the market's
// prefix), an http(s) URL, or a mail or phone link.
func (s *snapshot) menuLink(raw string) string {
	if raw == "" || strings.ContainsAny(raw, "\\\r\n\t <>\"'") || strings.HasPrefix(raw, "//") {
		return ""
	}
	if strings.HasPrefix(raw, "/") {
		return s.sel.Prefix + raw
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
func (s *snapshot) images(ids []int64) ([]data.Image, error) {
	if len(ids) == 0 {
		return []data.Image{}, nil
	}
	rows, err := s.q.NativeMedia(s.ctx, ids)
	if err != nil {
		return nil, err
	}
	texts, err := s.translations("image", ids)
	if err != nil {
		return nil, err
	}
	out := make([]data.Image, 0, len(rows))
	for _, r := range rows {
		if r.Url == "" {
			continue
		}
		out = append(out, data.Image{ID: strconv.FormatInt(r.ID, 10), Src: sites.MediaURL(s.ctx, r.Url), Alt: pick(texts[r.ID]["alt"], r.AltText), Width: int(r.Width), Height: int(r.Height), Sizes: []data.ImageSize{}})
	}
	return out, nil
}
