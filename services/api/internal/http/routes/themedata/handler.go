// Package themedata exposes a closed public projection to developer-only grants.
package themedata

import (
	"context"
	"errors"
	"reflect"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/modules/developer"
	module "tabcommerce.io/api/internal/modules/themedata"
	"tabcommerce.io/domain/reviews"
	"tabcommerce.io/domain/storefront/data"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/themeproto/refs"
)

type Handler struct {
	auth    *developer.Service
	service *module.Service
}

func NewHandler(auth *developer.Service, service *module.Service) *Handler {
	return &Handler{auth: auth, service: service}
}

type Authorization struct {
	Authorization string `header:"Authorization" maxLength:"128"`
}
type pageInput struct {
	Authorization
	Body data.DevelopmentPageRequest
}
type marketsInput struct {
	Authorization
	Body data.DevelopmentVersion
}
type productsInput struct {
	Authorization
	Body data.DevelopmentProductRequest
}
type reviewsInput struct {
	Authorization
	Body data.DevelopmentReviewRequest
}
type pageOutput struct {
	Body platformhttp.Envelope[data.DevelopmentResult[*data.PageData]]
}
type marketsOutput struct {
	Body platformhttp.Envelope[data.DevelopmentResult[*data.MarketDirectory]]
}
type productsOutput struct {
	Body platformhttp.Envelope[data.DevelopmentResult[*data.ProductQueryResult]]
}
type reviewsOutput struct {
	Body platformhttp.Envelope[data.DevelopmentResult[reviews.List]]
}

func (h *Handler) Register(api huma.API) {
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[refs.Ref](), reflect.TypeFor[DeveloperThemeRef]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Ref](), reflect.TypeFor[DeveloperDataRef]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Route](), reflect.TypeFor[DeveloperDataRoute]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.PageDataRequest](), reflect.TypeFor[DeveloperDataPageDataRequest]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Context](), reflect.TypeFor[DeveloperDataContext]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Shop](), reflect.TypeFor[DeveloperDataShop]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.ImageSize](), reflect.TypeFor[DeveloperDataImageSize]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Image](), reflect.TypeFor[DeveloperDataImage]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Option](), reflect.TypeFor[DeveloperDataOption]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Variant](), reflect.TypeFor[DeveloperDataVariant]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.CollectionRef](), reflect.TypeFor[DeveloperDataCollectionRef]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Product](), reflect.TypeFor[DeveloperDataProduct]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Collection](), reflect.TypeFor[DeveloperDataCollection]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Page](), reflect.TypeFor[DeveloperDataPage]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Article](), reflect.TypeFor[DeveloperDataArticle]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Blog](), reflect.TypeFor[DeveloperDataBlog]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.MenuItem](), reflect.TypeFor[DeveloperDataMenuItem]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Menu](), reflect.TypeFor[DeveloperDataMenu]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Alternate](), reflect.TypeFor[DeveloperDataAlternate]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.PageData](), reflect.TypeFor[DeveloperDataPageData]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.MarketPath](), reflect.TypeFor[DeveloperDataMarketPath]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Market](), reflect.TypeFor[DeveloperDataMarket]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.MarketDirectory](), reflect.TypeFor[DeveloperDataMarketDirectory]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.ProductFilter](), reflect.TypeFor[DeveloperDataProductFilter]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.ProductQuery](), reflect.TypeFor[DeveloperDataProductQuery]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.FacetValue](), reflect.TypeFor[DeveloperDataFacetValue]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.Facet](), reflect.TypeFor[DeveloperDataFacet]())
	api.OpenAPI().Components.Schemas.RegisterTypeAlias(reflect.TypeFor[data.ProductQueryResult](), reflect.TypeFor[DeveloperDataProductQueryResult]())

	op := func(id, path string) huma.Operation {
		return huma.Operation{OperationID: id, Method: "POST", Path: "/api/v1/developer/data/" + path, Tags: []string{"developer"}, MaxBodyBytes: 256 << 10, Errors: []int{400, 401, 409, 413, 422, 429, 503}, Middlewares: huma.Middlewares{func(c huma.Context, next func(huma.Context)) {
			c.SetHeader("Cache-Control", "private, no-store")
			c.SetHeader("Referrer-Policy", "no-referrer")
			next(c)
		}}}
	}
	huma.Register(api, op("getDeveloperPageData", "page-data"), h.page)
	huma.Register(api, op("getDeveloperMarkets", "markets"), h.markets)
	huma.Register(api, op("queryDeveloperProducts", "products"), h.products)
	huma.Register(api, op("listDeveloperPublicReviews", "reviews"), h.reviews)
}
func (h *Handler) authorize(ctx context.Context, header string) (developer.Identity, error) {
	return h.authorizeFor(ctx, header, "")
}

// authorizeFor also requires the Admin permission that guards the same data
// (empty: themes.read through the scope alone).
func (h *Handler) authorizeFor(ctx context.Context, header, permission string) (developer.Identity, error) {
	parts := strings.Fields(header)
	if len(parts) != 2 || parts[0] != "Bearer" {
		return developer.Identity{}, platformhttp.NewHumaError(401, "device_unauthorized", "Developer authorization required")
	}
	var id developer.Identity
	var err error
	if permission == "" {
		id, err = h.auth.Authorize(ctx, parts[1], "theme.read")
	} else {
		id, err = h.auth.AuthorizePermission(ctx, parts[1], "theme.read", permission)
	}
	if err != nil {
		return developer.Identity{}, platformhttp.NewHumaError(401, "device_unauthorized", "Developer authorization ended")
	}
	return id, nil
}
func (h *Handler) page(ctx context.Context, in *pageInput) (*pageOutput, error) {
	id, err := h.authorize(ctx, in.Authorization.Authorization)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Page(module.WithDevice(ctx, id.DeviceID), id.StoreID, in.Body.Context, in.Body.Request)
	if err != nil {
		return nil, mapError(err)
	}
	return &pageOutput{Body: platformhttp.Data(data.DevelopmentResult[*data.PageData]{SchemaVersion: 1, Value: out})}, nil
}
func (h *Handler) markets(ctx context.Context, in *marketsInput) (*marketsOutput, error) {
	// The Admin's market list needs markets.read (getMarkets).
	id, err := h.authorizeFor(ctx, in.Authorization.Authorization, "markets.read")
	if err != nil {
		return nil, err
	}
	out, err := h.service.Directory(module.WithDevice(ctx, id.DeviceID), id.StoreID)
	if err != nil {
		return nil, mapError(err)
	}
	return &marketsOutput{Body: platformhttp.Data(data.DevelopmentResult[*data.MarketDirectory]{SchemaVersion: 1, Value: out})}, nil
}
func (h *Handler) products(ctx context.Context, in *productsInput) (*productsOutput, error) {
	id, err := h.authorize(ctx, in.Authorization.Authorization)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Products(module.WithDevice(ctx, id.DeviceID), id.StoreID, in.Body.Context, in.Body.Request)
	if err != nil {
		return nil, mapError(err)
	}
	return &productsOutput{Body: platformhttp.Data(data.DevelopmentResult[*data.ProductQueryResult]{SchemaVersion: 1, Value: out})}, nil
}
func (h *Handler) reviews(ctx context.Context, in *reviewsInput) (*reviewsOutput, error) {
	id, err := h.authorize(ctx, in.Authorization.Authorization)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Reviews(module.WithDevice(ctx, id.DeviceID), id.StoreID, in.Body.Request)
	if err != nil {
		return nil, mapError(err)
	}
	return &reviewsOutput{Body: platformhttp.Data(data.DevelopmentResult[reviews.List]{SchemaVersion: 1, Value: out})}, nil
}
func mapError(err error) error {
	switch {
	case errors.Is(err, module.ErrInvalid):
		return platformhttp.NewHumaError(400, "invalid_theme_data", err.Error())
	case errors.Is(err, module.ErrBusy):
		return platformhttp.NewHumaError(429, "theme_data_busy", err.Error())
	default:
		return platformhttp.NewHumaError(503, "theme_data_unavailable", "Public theme data is temporarily unavailable")
	}
}

// Namespaced wire schemas avoid collisions with Admin resource models.
type DeveloperDataRef data.Ref
type DeveloperDataRoute data.Route
type DeveloperDataPageDataRequest data.PageDataRequest
type DeveloperDataContext data.Context
type DeveloperDataShop data.Shop
type DeveloperDataImageSize data.ImageSize
type DeveloperDataImage data.Image
type DeveloperDataOption data.Option
type DeveloperDataVariant data.Variant
type DeveloperDataCollectionRef data.CollectionRef
type DeveloperDataProduct data.Product
type DeveloperDataCollection data.Collection
type DeveloperDataPage data.Page
type DeveloperDataArticle data.Article
type DeveloperDataBlog data.Blog
type DeveloperDataMenuItem data.MenuItem
type DeveloperDataMenu data.Menu
type DeveloperDataAlternate data.Alternate
type DeveloperDataPageData data.PageData
type DeveloperDataMarketPath data.MarketPath
type DeveloperDataMarket data.Market
type DeveloperDataMarketDirectory data.MarketDirectory
type DeveloperDataProductFilter data.ProductFilter
type DeveloperDataProductQuery data.ProductQuery
type DeveloperDataFacetValue data.FacetValue
type DeveloperDataFacet data.Facet
type DeveloperDataProductQueryResult data.ProductQueryResult

type DeveloperThemeRef refs.Ref
