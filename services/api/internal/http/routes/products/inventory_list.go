package products

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	module "tabcommerce.io/api/internal/modules/products"
	platformhttp "tabcommerce.io/platform/http"
)

type inventoryListInput struct {
	Page       int    `query:"page" minimum:"1" maximum:"100000" default:"1"`
	PerPage    int    `query:"per_page" minimum:"1" maximum:"100" default:"25"`
	Q          string `query:"q" maxLength:"200"`
	View       string `query:"view" enum:"all,tracked,untracked,outofstock,low" default:"all"`
	Sort       string `query:"sort" enum:"title_asc,title_desc,sku_asc,quantity_asc,quantity_desc" default:"title_asc"`
	LocationID int64  `query:"location_id" minimum:"-1" default:"-1" doc:"Filter stock balances to a specific location: -1 for all locations, 0 for Unassigned, or a positive location ID"`
}
type inventoryListOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[platformhttp.Connection[module.InventoryItem]]
}

func (h *Handler) registerInventoryList(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "listInventory", Method: http.MethodGet, Path: "/api/v1/inventory", Summary: "List current Woo inventory owners", Description: "Search and filter before pagination. Shared stock appears once on its parent. Quantity is null for untracked or unknown stock. See inventory.md.", Tags: []string{"products"}, Errors: []int{401, 403, 422, 503, 504}}, h.inventoryList)
}
func (h *Handler) inventoryList(ctx context.Context, in *inventoryListInput) (*inventoryListOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	query := module.InventoryQuery{Page: in.Page, PerPage: in.PerPage, Q: in.Q, View: in.View, Sort: in.Sort}
	if in.LocationID >= 0 {
		id := in.LocationID
		query.LocationID = &id
	}
	page, err := h.products.ListInventory(ctx, storeID, query)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	if page.Items == nil {
		page.Items = []module.InventoryItem{}
	}
	return &inventoryListOutput{CacheControl: "private, no-store", Body: platformhttp.List(page.Items, platformhttp.PageInfo{HasNextPage: in.Page*in.PerPage < page.Total, HasPreviousPage: in.Page > 1, TotalCount: &page.Total})}, nil
}
