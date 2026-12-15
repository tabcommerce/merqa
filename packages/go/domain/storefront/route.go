package storefront

import (
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"tabcommerce.io/domain/storefront/data"
)

const ShopPath = "collections/all"

type Route struct {
	Kind    string
	Path    string // Catalog handle, qualified content path, or account endpoint.
	Page    int
	Variant string
	Order   string // Cart recovery id. Order pages use only Key.
	Key     string
	Value   string // Order number or address type.
}

var accountOrderNumber = regexp.MustCompile(`^[A-Za-z0-9-]{0,10}[0-9]{1,20}[A-Za-z0-9-]{0,10}$`)

func AccountRoute(rest string) (Route, bool) {
	endpoint, value, nested := strings.Cut(rest, "/")
	route := Route{Kind: "account", Path: endpoint, Page: 1, Value: value}
	switch endpoint {
	case "", "login", "register", "logout", "profile", "wishlist":
		if !nested {
			return route, true
		}
	case "orders":
		if !nested || accountOrderNumber.MatchString(value) {
			return route, true
		}
	case "addresses":
		if !nested || value == "billing" || value == "shipping" {
			return route, true
		}
	}
	return Route{}, false
}

// Templates lists the templates needed before resolving a route.
func (r Route) Templates() []string {
	switch r.Kind {
	case "index", "product", "cart":
		return []string{r.Kind}
	case "order_received":
		return []string{"thank-you"}
	case "order_pay":
		return []string{"404"}
	case "account":
		// The platform account center renders no theme template; a theme may take it over (customer-account-pages.md).
		return []string{"customers/app", "customers/wishlist"}
	case "collection", "shop":
		return []string{"collection"}
	case "search":
		// Themes from before the search template list results with their collection template.
		return []string{"search", "collection"}
	case "metaobject":
		kind, _, _ := strings.Cut(r.Path, "/")
		return []string{"metaobject", "metaobject." + kind}
	case "page":
		kind, _, _ := data.ContentPath(r.Path)
		if kind != "" {
			return []string{kind}
		}
	}
	return []string{"404"}
}

// TemplateOf maps a resolved resource to its template.
func TemplateOf(kind string) string {
	switch kind {
	case "index", "product", "collection", "page", "blog", "article", "metaobject":
		return kind
	case "shop":
		return "collection"
	}
	return "404"
}

var (
	slugPath       = regexp.MustCompile(`^[\p{L}\p{N}%._~-]+(/[\p{L}\p{N}%._~-]+)*$`)
	variantID      = regexp.MustCompile(`^[0-9]{1,20}$`)
	recoveryPath   = regexp.MustCompile(`^checkouts/recover/([1-9][0-9]{0,18})$`)
	orderKey       = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)
	metaobjectPath = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}/[a-z0-9][a-z0-9_-]{0,99}$`)
	pageNumber     = regexp.MustCompile(`^[1-9][0-9]{0,3}$`)
)

// ParseRoute accepts only public storefront paths after market selection.
// Unknown paths may still be explicit redirect sources, never implicit pages.
func ParseRoute(rawPath string, query url.Values) (route Route, redirect string, ok bool) {
	if rawPath == "" || rawPath == "/" {
		return Route{Kind: "index", Page: 1}, "", true
	}
	p, absolute := strings.CutPrefix(rawPath, "/")
	if !absolute || path.Clean(rawPath) != rawPath || !slugPath.MatchString(p) {
		return Route{}, "", false
	}
	first, rest, _ := strings.Cut(p, "/")
	single := rest != "" && !strings.Contains(rest, "/")
	kind, _, _ := data.ContentPath(p)
	route.Page = 1
	switch {
	case p == ShopPath:
		route.Kind = "shop"
	case first == "collections" && single:
		route.Kind, route.Path = "collection", rest
	case first == "products" && single:
		route.Kind, route.Path = "product", rest
		if v := query.Get("variant"); variantID.MatchString(v) {
			route.Variant = v
		}
	case kind != "":
		route.Kind, route.Path = "page", p
	case first == "pages" && metaobjectPath.MatchString(rest):
		route.Kind, route.Path = "metaobject", rest
	case p == "cart" || p == "checkout" || p == "search" || p == "withdrawal":
		route.Kind = p
	case first == "account":
		route, ok = AccountRoute(rest)
		if !ok {
			return Route{}, "", false
		}
	case recoveryPath.MatchString(p):
		route.Kind, route.Order = "recovery", recoveryPath.FindStringSubmatch(p)[1]
	case p == "checkouts/thank-you" || p == "checkouts/pay":
		route.Kind = "order_received"
		if p == "checkouts/pay" {
			route.Kind = "order_pay"
		}
		if k := query.Get("key"); orderKey.MatchString(k) {
			route.Key = k
		}
	default:
		return Route{}, "", false
	}
	if query.Has("page") && (route.Kind == "shop" || route.Kind == "collection" || route.Kind == "search" || kind == "blog" || (route.Kind == "account" && rest == "orders")) {
		if !pageNumber.MatchString(query.Get("page")) {
			return Route{}, "", false
		}
		route.Page, _ = strconv.Atoi(query.Get("page"))
	}
	return route, "", true
}

// PageURL receives a canonical listing path without query parameters.
func PageURL(base string, n int) string {
	if n <= 1 {
		return base
	}
	return base + "?page=" + strconv.Itoa(n)
}
