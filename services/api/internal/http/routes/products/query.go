package products

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"net/http"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	"tabcommerce.io/api/internal/modules/products"
	platformhttp "tabcommerce.io/platform/http"
)

// Read-only POST keeps large catalog selections out of URLs. The scope may be an
// unsaved draft; Woo filters before pagination and no product copy is persisted.
type queryInput struct {
	Body struct {
		Page       int      `json:"page" minimum:"1" default:"1"`
		PerPage    int      `json:"per_page" minimum:"1" maximum:"100" default:"25"`
		Collection int64    `json:"collection,omitempty" minimum:"0" doc:"Independent collection membership; admin can inspect hidden collections."`
		Q          string   `json:"q" maxLength:"200"`
		IncludeIDs *[]int64 `json:"include_ids,omitempty" maxItems:"5000" doc:"Omitted means unrestricted; an empty list matches no products."`
		ExcludeIDs []int64  `json:"exclude_ids,omitempty" maxItems:"5000"`
		Sort       string   `json:"sort" enum:"title_asc,title_desc,newest,oldest" default:"title_asc"`
	}
}

func (h *Handler) registerQuery(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "queryProducts", Method: http.MethodPost, Path: "/api/v1/products/query", Summary: "Query products within a draft catalog selection", Description: "Read-only. Includes and excludes apply before Woo pagination. No products are persisted on the platform.", Tags: []string{"products"}}, h.query)
}
func (h *Handler) query(ctx context.Context, in *queryInput) (*listOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range in.Body.ExcludeIDs {
		if id < 1 {
			return nil, huma.Error422UnprocessableEntity("Product IDs must be positive")
		}
	}
	if in.Body.IncludeIDs != nil {
		for _, id := range *in.Body.IncludeIDs {
			if id < 1 {
				return nil, huma.Error422UnprocessableEntity("Product IDs must be positive")
			}
		}
	}
	rows, res, err := h.products.List(ctx, storeID, products.ListQuery{Collection: in.Body.Collection, Page: in.Body.Page, PerPage: in.Body.PerPage, Search: in.Body.Q, IncludeIDs: in.Body.IncludeIDs, ExcludeIDs: in.Body.ExcludeIDs, Sort: in.Body.Sort})
	if err != nil {
		return nil, mapError(err)
	}
	return &listOutput{Body: platformhttp.List(rows, wooerr.PageInfo(in.Body.Page, res))}, nil
}
