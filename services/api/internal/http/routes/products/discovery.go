package products

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"strings"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/products"
	platformhttp "tabcommerce.io/platform/http"
	"unicode/utf8"
)

type ProductDiscoverySettings products.DiscoverySettings
type ProductDiscoveryInput products.DiscoveryInput
type discoveryInput struct{ Body ProductDiscoveryInput }
type discoveryOutput struct {
	Body platformhttp.Envelope[ProductDiscoverySettings]
}

type ProductRecommendationList products.RecommendationList
type recommendationListInput struct {
	Page    int    `query:"page" default:"1" minimum:"1"`
	PerPage int    `query:"per_page" default:"20" minimum:"1" maximum:"50"`
	Search  string `query:"search" maxLength:"100"`
}
type recommendationListOutput struct {
	Body platformhttp.Envelope[ProductRecommendationList]
}

func (h *Handler) registerDiscovery(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "getProductDiscoveryReport", Method: "GET", Path: "/api/v1/products/discovery/report", Summary: "Read bounded search and recommendation observations", Tags: []string{"products"}, Errors: []int{401, 403, 422, 503, 504}}, h.discoveryReport)
	huma.Register(api, huma.Operation{OperationID: "listProductDiscoveryRecommendations", Method: "GET", Path: "/api/v1/products/discovery/recommendations", Summary: "List store products with native recommendation summary", Tags: []string{"products"}, Errors: []int{401, 403, 422, 503, 504}}, h.recommendationsList)

	huma.Register(api, huma.Operation{OperationID: "getProductRecommendations", Method: "GET", Path: "/api/v1/products/{product_id}/recommendations", Summary: "Read native product recommendations", Tags: []string{"products"}, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.recommendations)
	huma.Register(api, huma.Operation{OperationID: "saveProductRecommendations", Method: "PUT", Path: "/api/v1/products/{product_id}/recommendations", Summary: "Save versioned related and complementary products", Tags: []string{"products"}, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.saveRecommendations)

	huma.Register(api, huma.Operation{OperationID: "getProductDiscovery", Method: "GET", Path: "/api/v1/products/discovery", Summary: "Read storefront filters, query boosts and discovery metadata", Tags: []string{"products"}, Errors: []int{401, 403, 409, 422, 503, 504}}, h.discovery)
	huma.Register(api, huma.Operation{OperationID: "saveProductDiscovery", Method: "PUT", Path: "/api/v1/products/discovery", Summary: "Save versioned storefront filters and query boosts", Tags: []string{"products"}, Errors: []int{401, 403, 409, 422, 503, 504}}, h.saveDiscovery)
}
func (h *Handler) discovery(ctx context.Context, _ *struct{}) (*discoveryOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.products.Discovery(ctx, store)
	if err != nil {
		return nil, mapError(err)
	}
	return &discoveryOutput{Body: platformhttp.Data(ProductDiscoverySettings(out))}, nil
}
func (h *Handler) saveDiscovery(ctx context.Context, in *discoveryInput) (*discoveryOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	if in.Body.Filters == nil || in.Body.Boosts == nil {
		return nil, huma.Error422UnprocessableEntity("Filters and boosts must be arrays")
	}
	seenFilters := make(map[string]struct{}, len(in.Body.Filters))
	for _, filter := range in.Body.Filters {
		key := strings.TrimSpace(filter.Key)
		if key == "" || key != filter.Key {
			return nil, huma.Error422UnprocessableEntity("Filter key is required")
		}
		if _, dup := seenFilters[key]; dup {
			return nil, huma.Error422UnprocessableEntity("Duplicate filter key")
		}
		seenFilters[key] = struct{}{}
		if utf8.RuneCountInString(filter.Label) > 80 {
			return nil, huma.Error422UnprocessableEntity("Filter label must be at most 80 characters")
		}
	}
	for _, boost := range in.Body.Boosts {
		if n := utf8.RuneCountInString(strings.TrimSpace(boost.Query)); n < 2 || n > 100 {
			return nil, huma.Error422UnprocessableEntity("Query needs 2–100 characters")
		}
		if len(boost.ProductIDs) == 0 {
			return nil, huma.Error422UnprocessableEntity("Choose at least one boosted product")
		}
		for _, id := range boost.ProductIDs {
			if id < 1 {
				return nil, huma.Error422UnprocessableEntity("Product IDs must be positive")
			}
		}
	}
	out, err := h.products.SaveDiscovery(ctx, actor, products.DiscoveryInput(in.Body))
	if err != nil {
		return nil, mapError(err)
	}
	return &discoveryOutput{Body: platformhttp.Data(ProductDiscoverySettings(out))}, nil
}

func (h *Handler) recommendationsList(ctx context.Context, in *recommendationListInput) (*recommendationListOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.products.RecommendationsList(ctx, store, in.Page, in.PerPage, in.Search)
	if err != nil {
		return nil, mapError(err)
	}
	return &recommendationListOutput{Body: platformhttp.Data(ProductRecommendationList(out))}, nil
}

type ProductRecommendationSettings products.RecommendationSettings
type ProductRecommendationInput products.RecommendationInput
type recommendationPath struct {
	ID int64 `path:"product_id" minimum:"1"`
}
type recommendationInput struct {
	ID   int64 `path:"product_id" minimum:"1"`
	Body ProductRecommendationInput
}
type recommendationOutput struct {
	Body platformhttp.Envelope[ProductRecommendationSettings]
}

func (h *Handler) recommendations(ctx context.Context, in *recommendationPath) (*recommendationOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.products.Recommendations(ctx, store, in.ID)
	if err != nil {
		return nil, mapError(err)
	}
	return &recommendationOutput{Body: platformhttp.Data(ProductRecommendationSettings(out))}, nil
}
func (h *Handler) saveRecommendations(ctx context.Context, in *recommendationInput) (*recommendationOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	for _, ids := range [][]int64{in.Body.RelatedIDs, in.Body.ComplementaryIDs} {
		if ids == nil {
			return nil, huma.Error422UnprocessableEntity("Selections must be arrays")
		}
		for _, id := range ids {
			if id < 1 || id == in.ID {
				return nil, huma.Error422UnprocessableEntity("Select other products")
			}
		}
	}
	out, err := h.products.SaveRecommendations(ctx, actor, in.ID, products.RecommendationInput(in.Body))
	if err != nil {
		return nil, mapError(err)
	}
	return &recommendationOutput{Body: platformhttp.Data(ProductRecommendationSettings(out))}, nil
}

type ProductDiscoveryReport products.DiscoveryReport
type discoveryReportOutput struct {
	Body platformhttp.Envelope[ProductDiscoveryReport]
}

func (h *Handler) discoveryReport(ctx context.Context, _ *struct{}) (*discoveryReportOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.products.DiscoveryReport(ctx, store)
	if err != nil {
		return nil, mapError(err)
	}
	return &discoveryReportOutput{Body: platformhttp.Data(ProductDiscoveryReport(out))}, nil
}
