package publicapi

import (
	"context"
	"strconv"

	"tabcommerce.io/api/internal/modules/products"
	platformhttp "tabcommerce.io/platform/http"
)

type InventoryItem products.InventoryItem
type InventoryLevel products.InventoryLevel
type inventoryInput struct {
	Page    int    `query:"page" minimum:"1" maximum:"100000" default:"1"`
	PerPage int    `query:"per_page" minimum:"1" maximum:"100" default:"25"`
	Q       string `query:"q" maxLength:"200"`
	View    string `query:"view" enum:"all,tracked,untracked,outofstock,low" default:"all"`
	Sort    string `query:"sort" enum:"title_asc,title_desc,sku_asc,quantity_asc,quantity_desc" default:"title_asc"`
}
type inventoryOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[InventoryItem]]
}
type setInventoryInput struct {
	ID   int64 `path:"product_id" minimum:"1"`
	Body struct {
		ExpectedQuantity int `json:"expected_quantity" minimum:"-1000000" maximum:"1000000"`
		Quantity         int `json:"quantity" minimum:"-1000000" maximum:"1000000"`
	}
}
type setInventoryOutput struct {
	Body platformhttp.Envelope[InventoryLevel]
}

func (h *Handler) inventory(ctx context.Context, in *inventoryInput) (*inventoryOutput, error) {
	page, e := h.products.ListInventory(ctx, admission(ctx).StoreID, products.InventoryQuery{Page: in.Page, PerPage: in.PerPage, Q: in.Q, View: in.View, Sort: in.Sort})
	if e != nil {
		return nil, mapError(e)
	}
	rows := make([]InventoryItem, 0, len(page.Items))
	for _, r := range page.Items {
		rows = append(rows, InventoryItem(r))
	}
	next := ""
	if in.Page*in.PerPage < page.Total {
		next = strconv.Itoa(in.Page + 1)
	}
	return &inventoryOutput{Body: platformhttp.List(rows, platformhttp.PageInfo{TotalCount: &page.Total, HasNextPage: next != "", HasPreviousPage: in.Page > 1, StartCursor: strconv.Itoa(in.Page), EndCursor: next})}, nil
}
func (h *Handler) setInventory(ctx context.Context, in *setInventoryInput) (*setInventoryOutput, error) {
	r, e := h.products.SetInventory(ctx, actor(ctx), in.ID, 0, in.Body.ExpectedQuantity, in.Body.Quantity)
	if e != nil {
		return nil, mapError(e)
	}
	return &setInventoryOutput{Body: platformhttp.Data(InventoryLevel(r))}, nil
}
