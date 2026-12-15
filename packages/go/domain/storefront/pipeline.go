package storefront

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"tabcommerce.io/domain/storefront/customgraph"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	themerefs "tabcommerce.io/themeproto/refs"
	"tabcommerce.io/themeproto/settings"
	themevalues "tabcommerce.io/themeproto/values"
)

const (
	PerPage            = 24
	CollectionProducts = 12
	ArticlesPerPage    = 12
)

func Candidates(ctx context.Context, reader themeproto.Reader, route Route, ok bool) ([]string, Route, error) {
	templates := []string{"404"}
	if ok {
		templates = append(route.Templates(), "404")
	}
	if ok && (route.Kind == "page" || route.Kind == "product" || route.Kind == "collection" || route.Kind == "metaobject") {
		files, err := reader.ListFiles(ctx, "templates/")
		if err != nil {
			return nil, Route{}, err
		}
		for _, file := range files {
			name := strings.TrimPrefix(file, "templates/")
			name = strings.TrimSuffix(strings.TrimSuffix(name, ".json"), ".liquid")
			if contentTemplate.MatchString(name) && !settings.IsMarketFile(file) {
				templates = append(templates, name)
			}
		}
	}
	fetchRoute := route
	if route.Kind == "cart" || route.Kind == "order_received" || route.Kind == "account" {
		fetchRoute = Route{Kind: "index", Page: 1}
	}
	if route.Kind == "search" {
		fetchRoute = Route{Kind: "shop", Page: route.Page}
	}
	return templates, fetchRoute, nil
}

func SelectTemplate(ctx context.Context, reader themeproto.Reader, route Route, ok bool, data *data.PageData, query url.Values, preview bool) string {
	if !ok || !data.Route.Found {
		return "404"
	}
	template := TemplateOf(data.Route.Kind)
	switch route.Kind {
	case "search":
		template = "search"
		if !HasTemplate(ctx, reader, template) {
			template = "collection"
		}
	case "cart":
		template = "cart"
	case "order_received":
		template = "thank-you"
	case "account":
		// The account center is the platform's; a theme takes it over with
		// customers/app (customer-account-pages.md).
		return "customers/app"
	}
	suffix := ""
	switch template {
	case "collection":
		if data.Collection != nil {
			suffix = data.Collection.TemplateSuffix
		}
	case "metaobject":
		if data.Metaobject != nil {
			candidate := "metaobject." + data.Metaobject.Type
			if data.Metaobject.TemplateSuffix != "" {
				candidate += "." + data.Metaobject.TemplateSuffix
			}
			if !contentTemplate.MatchString(candidate) {
				return "404"
			}
			if data.Metaobject.TemplateSuffix != "" || HasTemplate(ctx, reader, candidate) {
				template = candidate
			}
		}
	case "product":
		if data.Product != nil {
			suffix = data.Product.TemplateSuffix
		}
	case "page":
		if data.Page != nil {
			suffix = data.Page.TemplateSuffix
		}
	case "article":
		if data.Article != nil {
			suffix = data.Article.TemplateSuffix
		}
	case "blog":
		if data.Blog != nil {
			suffix = data.Blog.TemplateSuffix
		}
	}
	if suffix != "" {
		candidate := template + "." + suffix
		if !contentTemplate.MatchString(candidate) {
			return "404"
		}
		// Like Shopify, an assignment to a template this theme lacks (often
		// one from a previous theme) renders the default template.
		if HasTemplate(ctx, reader, candidate) {
			template = candidate
		}
	}
	// A preview may inspect another template of the same resource type without
	// changing the merchant's saved assignment. Public URLs ignore this parameter.
	if requested := query.Get("__merqa_template"); preview && requested != "" {
		base := TemplateOf(data.Route.Kind)
		if route.Kind == "search" {
			base = "search"
		}
		if requested != base && (!contentTemplate.MatchString(requested) || !strings.HasPrefix(requested, base+".")) {
			return "404"
		}
		template = requested
	}
	// Missing templates never send visitors to the WordPress theme.
	if !HasTemplate(ctx, reader, template) {
		return "404"
	}
	return template
}

var contentTemplate = regexp.MustCompile(`^((page|product|blog|article|collection)\.[a-z0-9_-]{1,100}|metaobject\.[a-z][a-z0-9_]{0,63}(\.[a-z0-9_-]{1,100})?)$`)

func HasTemplate(ctx context.Context, reader themeproto.Reader, name string) bool {
	// A market context file overrides a template; it never is one.
	if settings.IsMarketFile("templates/" + name + ".json") {
		return false
	}
	for _, p := range []string{"templates/" + name + ".json", "templates/" + name + ".liquid"} {
		if _, err := reader.GetThemeFile(ctx, p); !errors.Is(err, themeproto.ErrThemeFileNotFound) {
			// Found, or a read error the render will report.
			return true
		}
	}
	return false
}

func DataRequest(ctx context.Context, reader themeproto.Reader, route Route, ok bool, templates []string, query url.Values, extra []data.Ref) (data.PageDataRequest, error) {
	var refs []themerefs.Ref
	var handles map[string][]string
	var plan *themerefs.DataPlan
	for _, template := range templates {
		// MarketReader already exposes the merged files and scopes Memo to
		// its chain. Passing the chain again would apply overrides twice.
		prepared, err := client.Prepare(ctx, reader, template, nil)
		if err != nil {
			return data.PageDataRequest{}, fmt.Errorf("prepare %s: %w", template, err)
		}
		refs = mergeRefs(refs, prepared.Refs)
		if len(prepared.Fonts) > 0 {
			if handles == nil {
				handles = make(map[string][]string)
			}
			handles[template] = prepared.Fonts
		}
		plan, err = themerefs.MergeDataPlans(plan, prepared.Plan)
		if err != nil {
			return data.PageDataRequest{}, err
		}
	}
	call := data.PageDataRequest{FontHandles: handles, DataPlan: plan, Route: data.Route{Kind: "index"}, Refs: make([]data.Ref, 0, len(refs)), CollectionProducts: CollectionProducts, PerPage: PerPage}
	if ok {
		call.Route = data.Route{Kind: route.Kind, Path: route.Path, Page: route.Page}
	}
	if route.Kind == "shop" || route.Kind == "collection" {
		q := CatalogQuery(query)
		call.Query = &q
	}
	if route.Kind == "page" {
		call.PerPage = ArticlesPerPage
	}
	full := 0
	for _, ref := range refs {
		// Past the Bridge's limit further picked products arrive as summaries.
		if ref.Full {
			if full++; full > data.MaxFullProducts {
				ref.Full = false
			}
		}
		call.Refs = append(call.Refs, data.Ref{Kind: ref.Kind, ID: ref.ID, Full: ref.Full})
	}
	call.Refs = append(call.Refs, extra...)

	return call, nil
}
func mergeRefs(a, b []themerefs.Ref) []themerefs.Ref {
	index := make(map[themerefs.Ref]int, len(a)+len(b))
	out := make([]themerefs.Ref, 0, len(a)+len(b))
	for _, list := range [][]themerefs.Ref{a, b} {
		for _, ref := range list {
			key := themerefs.Ref{Kind: ref.Kind, ID: ref.ID}
			if i, seen := index[key]; seen {
				out[i].Full = out[i].Full || ref.Full
				continue
			}
			index[key] = len(out)
			out = append(out, ref)
		}
	}
	return out
}

// ApplyCustomData projects the page's Custom Data graph into Liquid, identically for the Storefront
// and CLI preview: every product and variant on the page gets its open fields (metafields), and the
// theme's declared plan its finite bindings.
func ApplyCustomData(page *data.PageData, plan *themerefs.DataPlan) error {
	if page.CustomData != nil {
		var err error
		customgraph.EachProduct(page, func(p *data.Product) {
			if err != nil {
				return
			}
			p.Metafields, err = themerefs.NodeMetafields(page.CustomData, themerefs.ResourceKey("product", p.ID))
			for i := range p.Variants {
				if v := &p.Variants[i]; err == nil && v.ID != p.ID {
					v.Metafields, err = themerefs.NodeMetafields(page.CustomData, themerefs.ResourceKey("variant", v.ID))
				}
			}
		})
		if err != nil {
			return err
		}
	}
	if plan == nil {
		return nil
	}
	projected := themevalues.Bindings{themerefs.ResourcesBinding: map[string]interface{}{}}
	for _, kind := range []string{"product", "collection", "page", "article", "shop", "metaobject"} {
		projected[kind] = map[string]interface{}{}
	}
	if err := themerefs.ApplyDataGraph(projected, plan, page.CustomData); err != nil {
		return err
	}
	page.CustomBindings = projected
	return nil
}
