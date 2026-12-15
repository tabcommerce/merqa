package themedata

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/storefront/customgraph"
	"tabcommerce.io/domain/storefront/data"
)

// graphSource answers customgraph's reads from the request's snapshot, so developer page data carries
// the same Custom Data graph the Storefront builds and CLI preview projects it the same way.
type graphSource struct{ v *view }

var _ customgraph.Source = graphSource{}

func (g graphSource) NativeFields(products, variants []int64) ([]customgraph.NativeField, error) {
	return g.v.catalog.Q.NativeFields(g.v.ctx, g.v.sel.Market.ID, g.v.locale(), products, variants)
}

func (g graphSource) Products(ids []int64) ([]data.Product, error) { return g.v.products(ids, nil) }

func (g graphSource) VariantProducts(variants []int64) (map[int64]int64, error) {
	rows, err := g.v.q.ThemeDataVariantProducts(g.v.ctx, variants)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, r := range rows {
		out[r.VariantID] = r.ProductID
	}
	return out, nil
}

func (g graphSource) Content(pages, articles []int64) ([]data.Page, []data.Article, error) {
	rows, err := g.v.q.ThemeDataContent(g.v.ctx, sqlc.ThemeDataContentParams{Ids: append(slices.Clone(pages), articles...), Kinds: []string{}})
	if err != nil {
		return nil, nil, err
	}
	var ps []data.Page
	var as []data.Article
	for _, r := range rows {
		switch {
		case r.Kind == "page" && slices.Contains(pages, r.ID):
			ps = append(ps, g.v.contentPage(r))
		case r.Kind == "article" && r.BlogSlug != "" && slices.Contains(articles, r.ID):
			as = append(as, g.v.article(r.ID, r.BlogSlug, r.Slug, r.Title, r.Excerpt, r.BodyHtml, r.AuthorName, r.Image, r.SeoTitle, r.SeoDescription, r.TemplateSuffix, r.PublishedAt.Time))
		}
	}
	return ps, as, nil
}

func (g graphSource) Collections(ids []int64) ([]data.Collection, error) {
	return g.v.collections(ids, nil)
}

func (g graphSource) Metaobjects(ids []int64) ([]customgraph.Metaobject, error) {
	rows, err := g.v.q.ThemeDataMetaobjectNodes(g.v.ctx, ids)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	var types []string
	for _, r := range rows {
		if !slices.Contains(types, r.Type) {
			types = append(types, r.Type)
		}
	}
	fieldTypes, err := g.v.q.ThemeDataMetaobjectFieldTypes(g.v.ctx, types)
	if err != nil {
		return nil, err
	}
	defs := make([]customgraph.MetaobjectFieldType, len(fieldTypes))
	for i, f := range fieldTypes {
		defs[i] = customgraph.MetaobjectFieldType{Type: f.Type, Key: f.Key, ValueType: f.ValueType, List: f.IsList}
	}
	out := make([]customgraph.Metaobject, 0, len(rows))
	for _, r := range rows {
		m, err := customgraph.PublicMetaobject(r.ID, r.Type, r.Handle, g.v.sel.Prefix+objectPath(r.Type, r.Handle), r.Fields, r.Edges, defs)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// objectPage resolves /pages/<type>/<handle> to a public entry (custom-data-storefront.md "Object pages").
func (v *view) objectPage(in data.PageDataRequest, out *data.PageData) error {
	typ, handle, ok := strings.Cut(in.Route.Path, "/")
	if !ok {
		out.Route.Found = false
		return nil
	}
	id, err := v.q.ThemeDataMetaobjectByHandle(v.ctx, sqlc.ThemeDataMetaobjectByHandleParams{Type: typ, Handle: handle})
	if errors.Is(err, pgx.ErrNoRows) {
		out.Route.Found = false
		return nil
	}
	if err != nil {
		return err
	}
	out.Metaobject = &data.MetaobjectPage{ID: strconv.FormatInt(id, 10), Type: typ, Handle: handle, Title: handle, URL: v.sel.Prefix + objectPath(typ, handle)}
	return nil
}

func objectPath(typ, handle string) string {
	return data.ObjectPath(typ, handle)
}

func nonNil(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}
