package products

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

func (s *Service) ListInventory(ctx context.Context, store uuid.UUID, in InventoryQuery) (InventoryPage, error) {
	location := int64(-1)
	if in.LocationID != nil {
		location = *in.LocationID
	}

	row, err := sqlc.New(s.deps.DB).ListNativeInventory(ctx, sqlc.ListNativeInventoryParams{LocationID: location, Search: in.Q, View: in.View, Sort: in.Sort, PageOffset: int64(in.Page-1) * int64(in.PerPage), PageSize: int32(in.PerPage)})
	if err != nil {
		return InventoryPage{}, err
	}
	page := InventoryPage{Total: int(row.Total), Page: in.Page, PerPage: in.PerPage}
	err = json.Unmarshal(row.Items, &page.Items)
	return page, err
}

type InventoryQuery = struct {
	Page       int    `json:"page"`
	PerPage    int    `json:"per_page"`
	Q          string `json:"q"`
	View       string `json:"view"`
	Sort       string `json:"sort"`
	LocationID *int64 `json:"location_id,omitempty"`
}
type InventoryItem struct {
	ID                int64  `json:"id"`
	ProductID         int64  `json:"product_id"`
	VariationID       int64  `json:"variation_id"`
	Name              string `json:"name"`
	Variant           string `json:"variant"`
	SKU               string `json:"sku"`
	ImageURL          string `json:"image_url"`
	Kind              string `json:"kind" enum:"simple,shared,variation"`
	ManageStock       bool   `json:"manage_stock"`
	Quantity          *int   `json:"quantity"`
	StockStatus       string `json:"stock_status"`
	LowStockThreshold int    `json:"low_stock_threshold"`
}
type InventoryPage struct {
	Items   []InventoryItem `json:"items"`
	Total   int             `json:"total"`
	Page    int             `json:"page"`
	PerPage int             `json:"per_page"`
}
