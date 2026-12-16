// Package sample supplies deterministic synthetic public data, never a live-data fallback.
package sample

import (
	"embed"
	"io/fs"
	"path"
	"strings"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
)

func Directory() *data.MarketDirectory {
	return &data.MarketDirectory{Markets: []data.Market{{ID: "sample", Name: "Sample market", Primary: true, Currency: "USD", Languages: []string{"en_US", "fr_FR"}, Paths: []data.MarketPath{{Locale: "en_US", Prefix: ""}, {Locale: "fr_FR", Prefix: "/fr"}}}}}
}
func Product(prefix string) data.Product {
	return data.Product{
		ID: "1001", Slug: "sample-shirt", URL: prefix + "/products/sample-shirt", Title: "Sample shirt", Type: "variable", SKU: "SAMPLE-001",
		DescriptionHTML: "<p>Synthetic cotton shirt for local theme development.</p>", PriceMin: 2500, PriceMax: 2900, InStock: true, Images: []data.Image{},
		Collections: []data.CollectionRef{{ID: "2001", Handle: "sample", Title: "Sample collection", URL: prefix + "/collections/sample"}},
		Options:     []data.Option{{Name: "Size", Values: []string{"S", "M"}}},
		Variants:    []data.Variant{{ID: "1002", Title: "Small", Price: 2500, InStock: true, Options: []string{"S"}}, {ID: "1003", Title: "Medium", Price: 2900, InStock: true, Options: []string{"M"}}},
		Reviews: &data.ProductReviews{
			Average: 4.5, Count: 2, Total: 2, Page: 1, Pages: 1,
			RatingCounts: map[string]int{"5": 1, "4": 1, "3": 0, "2": 0, "1": 0},
			Allowed:      true,
			Items: []data.ProductReview{
				{ID: 9001, ProductID: 1001, ProductName: "Sample shirt", Reviewer: "Alex M.", Text: "Soft fabric and consistent sizing.", Rating: 5, Verified: true, CreatedAt: "2026-01-10 12:00:00", Media: []data.ProductReviewMedia{}, Replies: []data.ProductReviewReply{}},
				{ID: 9002, ProductID: 1001, ProductName: "Sample shirt", Reviewer: "Sam K.", Text: "Comfortable everyday fit.", Rating: 4, Verified: true, CreatedAt: "2026-01-08 09:30:00", Media: []data.ProductReviewMedia{}, Replies: []data.ProductReviewReply{}},
			},
		},
	}
}
func Query(in data.ProductQuery, sel storefront.Selection) data.ProductQueryResult {
	products := []data.Product{}
	p := Product(sel.Prefix)
	search := strings.ToLower(strings.Join(strings.Fields(in.Search), " "))
	matches := search == "" || strings.Contains(strings.ToLower(p.Title), search) || strings.Contains(strings.ToLower(p.SKU), search)
	if in.Prefix {
		matches = strings.Contains(" "+strings.ToLower(p.Title), " "+search) || strings.HasPrefix(strings.ToLower(p.SKU), search)
	}
	if matches && (in.Collection == 0 || in.Collection == 2001) {
		products = append(products, p)
	}
	total := len(products)
	page := in.Page
	if page < 1 {
		page = 1
	}
	if page > 1 {
		products = []data.Product{}
	}
	return data.ProductQueryResult{Products: products, Total: total, Page: page, Pages: 1, Facets: []data.Facet{}}
}

// Sample media and navigation, so the editor's image and menu pickers (the
// checkout and account logo, the account navigation) work on sample data. As
// with the sample products, a sample reference pushed to a real store
// resolves to nothing there.
const (
	LogoID = "sample-image-logo"
	MenuID = "sample-menu-main"
	// AssetPath is where the CLI serves the sample image files.
	AssetPath = "/__merqa/sample/"
)

//go:embed assets/*.svg
var assets embed.FS

// Asset is one sample image file by name (no directories).
func Asset(name string) ([]byte, error) {
	if name == "" || path.Base(name) != name {
		return nil, fs.ErrNotExist
	}
	return assets.ReadFile("assets/" + name)
}

// Images are the sample media library.
func Images() []data.Image {
	return []data.Image{
		{ID: LogoID, Src: AssetPath + "logo.svg", Alt: "Merqa sample logo", Width: 360, Height: 96},
		{ID: "sample-image-landscape", Src: AssetPath + "landscape.svg", Alt: "Sample landscape", Width: 1600, Height: 900},
		{ID: "sample-image-portrait", Src: AssetPath + "portrait.svg", Alt: "Sample portrait", Width: 900, Height: 1200},
		{ID: "sample-image-square", Src: AssetPath + "square.svg", Alt: "Sample product photo", Width: 1200, Height: 1200},
	}
}

// Image is one sample image by id.
func Image(id string) (data.Image, bool) {
	for _, image := range Images() {
		if image.ID == id {
			return image, true
		}
	}
	return data.Image{}, false
}

// MainMenu is the sample store's navigation menu.
func MainMenu(prefix string) data.Menu {
	return data.Menu{ID: MenuID, Title: "Main menu", Items: []data.MenuItem{
		{Title: "Shop all", URL: prefix + "/collections/all", Items: []data.MenuItem{}},
		{Title: "About", URL: prefix + "/pages/about", Items: []data.MenuItem{}},
		{Title: "Journal", URL: prefix + "/blogs/journal", Items: []data.MenuItem{}},
	}}
}

// Policies are the sample store's policy pages (the platform pages' footers list a store's).
func Policies(prefix string) []data.Policy {
	return []data.Policy{
		{Type: "refund", Title: "Refund policy", URL: prefix + "/policies/refund-policy"},
		{Type: "privacy", Title: "Privacy policy", URL: prefix + "/policies/privacy-policy"},
		{Type: "terms", Title: "Terms of service", URL: prefix + "/policies/terms-of-service"},
		{Type: "shipping", Title: "Shipping policy", URL: prefix + "/policies/shipping-policy"},
	}
}

// ShopName names the sample store on every sample page, the platform's
// checkout and account previews included.
const ShopName = "Merqa sample store"

// Page resolves the same structured request the Bridge accepts, using only fixtures.
func Page(in data.PageDataRequest, sel storefront.Selection) *data.PageData {
	prefix := sel.Prefix
	p := Product(prefix)
	out := &data.PageData{Shop: data.Shop{Name: ShopName, Description: "Synthetic preview data", Policies: Policies(prefix), Currency: "USD", CurrencyDecimals: 2, CurrencySymbol: "$", Locale: sel.Locale, Market: sel.Market.ID, URLPrefix: prefix}}
	storefront.LocalizeMoney(&out.Shop)
	out.Route.Kind = in.Route.Kind
	out.Route.Found = true
	collection := data.Collection{ID: "2001", Slug: "sample", URL: prefix + "/collections/sample", Title: "Sample collection", ProductCount: 1, Products: []data.Product{p}, Page: in.Route.Page, Pages: 1}
	page := data.Page{ID: "3001", Slug: "about", URL: prefix + "/pages/about", Title: "About the sample store", ContentHTML: "<p>This is synthetic content.</p>"}
	article := data.Article{ID: "4001", Slug: "sample-story", URL: prefix + "/blogs/journal/sample-story", Title: "Sample story", ContentHTML: "<p>A synthetic article.</p>", Excerpt: "Synthetic excerpt", Author: "Sample author", PublishedAt: "2026-01-01T12:00:00Z"}
	blog := data.Blog{ID: "5001", Slug: "journal", URL: prefix + "/blogs/journal", Title: "Sample journal", ArticleCount: 1, Articles: []data.Article{article}, Page: in.Route.Page, Pages: 1}
	switch in.Route.Kind {
	case "index":
	case "product":
		if in.Route.Path == p.Slug {
			out.Product = &p
		} else {
			out.Route.Found = false
		}
	case "shop", "collection":
		if in.Route.Kind != "shop" && in.Route.Path != "sample" {
			out.Route.Found = false
			break
		}
		if in.Route.Kind == "shop" {
			collection.URL = prefix + "/collections/all"
		}
		if in.Query != nil {
			q := Query(*in.Query, sel)
			collection.Products = q.Products
			collection.ProductCount = q.Total
		}
		out.Collection = &collection
	case "page":
		switch in.Route.Path {
		case "pages/about":
			out.Page = &page
		case "blogs/journal":
			out.Route.Kind = "blog"
			out.Blog = &blog
		case "blogs/journal/sample-story":
			out.Route.Kind = "article"
			out.Article = &article
		default:
			out.Route.Found = false
		}
	default:
		out.Route.Found = false
	}
	for _, ref := range in.Refs {
		switch ref.Kind {
		case "product":
			if ref.ID == p.ID {
				out.Resources.Products = append(out.Resources.Products, p)
			}
		case "collection":
			if ref.ID == collection.ID {
				out.Resources.Collections = append(out.Resources.Collections, collection)
			}
		case "page":
			if ref.ID == page.ID {
				out.Resources.Pages = append(out.Resources.Pages, page)
			}
		case "blog":
			if ref.ID == blog.ID {
				out.Resources.Blogs = append(out.Resources.Blogs, blog)
			}
		case "image":
			if image, ok := Image(ref.ID); ok {
				out.Resources.Images = append(out.Resources.Images, image)
			}
		case "menu":
			if ref.ID == MenuID {
				out.Resources.Menus = append(out.Resources.Menus, MainMenu(prefix))
			}
		}
	}
	out.Alternates = []data.Alternate{{Market: "sample", Locale: "en_US", Hreflang: "en", URL: "/"}, {Market: "sample", Locale: "fr_FR", Hreflang: "fr", URL: "/fr/"}, {Market: "sample", Locale: "en_US", Hreflang: "x-default", URL: "/"}}
	return out
}
