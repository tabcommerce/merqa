package commerceread

import (
	"slices"

	"tabcommerce.io/domain/storefront/customgraph"
	"tabcommerce.io/domain/storefront/data"
)

// graphSource answers customgraph's reads from the page's snapshot, as the shopper sees the store
// in the selected market and language.
type graphSource struct{ s *snapshot }

var _ customgraph.Source = graphSource{}

func (g graphSource) NativeFields(products, variants []int64) ([]customgraph.NativeField, error) {
	return g.s.discovery.NativeFields(g.s.ctx, g.s.sel.Market.ID, g.s.locale(), products, variants)
}

func (g graphSource) Products(ids []int64) ([]data.Product, error) { return g.s.products(ids, nil) }

func (g graphSource) VariantProducts(variants []int64) (map[int64]int64, error) {
	owners, err := g.s.q.NativeConcreteOwners(g.s.ctx, variants)
	if err != nil {
		return nil, err
	}
	out := map[int64]int64{}
	for _, o := range owners {
		if o.VariantID != 0 {
			out[o.VariantID] = o.ProductID
		}
	}
	return out, nil
}

func (g graphSource) Content(pages, articles []int64) ([]data.Page, []data.Article, error) {
	rows, texts, err := g.s.content(append(slices.Clone(pages), articles...), "", nil)
	if err != nil {
		return nil, nil, err
	}
	var blogs []int64
	for _, r := range rows {
		if r.Kind == "article" && r.BlogSlug != "" {
			blogs = append(blogs, r.BlogID)
		}
	}
	blogTexts, err := g.s.translations("post", blogs)
	if err != nil {
		return nil, nil, err
	}
	var ps []data.Page
	var as []data.Article
	for _, r := range rows {
		switch {
		case r.Kind == "page" && slices.Contains(pages, r.ID):
			ps = append(ps, g.s.page(r, texts[r.ID]))
		case r.Kind == "article" && r.BlogSlug != "" && slices.Contains(articles, r.ID):
			blogSlug := pick(blogTexts[r.BlogID]["slug"], r.BlogSlug)
			as = append(as, g.s.article(r.ID, blogSlug, r.Slug, r.Title, r.Excerpt, r.BodyHtml, r.AuthorName, r.Image, r.SeoTitle, r.SeoDescription, r.TemplateSuffix, r.PublishedAt.Time, texts[r.ID]))
		}
	}
	return ps, as, nil
}

func (g graphSource) Collections(ids []int64) ([]data.Collection, error) {
	return g.s.collections(ids, nil)
}

func (g graphSource) Metaobjects(ids []int64) ([]customgraph.Metaobject, error) {
	rows, err := g.s.q.PublicMetaobjectNodes(g.s.ctx, ids)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	var types []string
	for _, r := range rows {
		if !slices.Contains(types, r.Type) {
			types = append(types, r.Type)
		}
	}
	fieldTypes, err := g.s.q.PublicMetaobjectFieldTypes(g.s.ctx, types)
	if err != nil {
		return nil, err
	}
	defs := make([]customgraph.MetaobjectFieldType, len(fieldTypes))
	for i, f := range fieldTypes {
		defs[i] = customgraph.MetaobjectFieldType{Type: f.Type, Key: f.Key, ValueType: f.ValueType, List: f.IsList}
	}
	out := make([]customgraph.Metaobject, 0, len(rows))
	for _, r := range rows {
		m, err := customgraph.PublicMetaobject(r.ID, r.Type, r.Handle, g.s.sel.Prefix+objectPath(r.Type, r.Handle), r.Fields, r.Edges, defs)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// objectPath is an object page's path (custom-data-storefront.md "Object pages").
func objectPath(typ, handle string) string {
	return data.ObjectPath(typ, handle)
}

func nonNil(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}
