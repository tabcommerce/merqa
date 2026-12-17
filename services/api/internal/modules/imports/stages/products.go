package stages

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/products"
)

type wooProduct struct {
	Vendor                                                                   *string
	ProductType                                                              *string  `json:"product_type"`
	ImageIDs                                                                 *[]int64 `json:"image_ids"`
	Tags                                                                     *[]string
	Title, Slug, Type, Description, SKU, Path, Weight, Width, Height, Length string
	Status                                                                   string `json:"post_status"`
	Excerpt                                                                  string `json:"short_description"`
	Regular                                                                  string `json:"regular_price"`
	Sale                                                                     string `json:"sale_price"`
	Tax                                                                      string `json:"tax_status"`
	Managed                                                                  string `json:"manage_stock"`
	Stock                                                                    json.Number
	StockStatus                                                              string `json:"stock_status"`
	Backorders, Virtual                                                      string
	SEO                                                                      json.RawMessage
}

func WriteProduct(ctx context.Context, tx pgx.Tx, store uuid.UUID, target int64, raw json.RawMessage) (int64, error) {
	var item wooProduct
	if err := json.Unmarshal(raw, &item); err != nil {
		return 0, err
	}
	if item.Type != "simple" && item.Type != "variable" {
		return 0, errors.New("unsupported Woo product type")
	}
	// Only the source permalink resolver can affirm that a published product is unprotected.
	if item.Status == "publish" && item.Path == "" {
		item.Status = "private"
	}
	managed, virtual := item.Managed == "yes", item.Virtual == "yes"
	in := products.ProductInput{Vendor: item.Vendor, ProductType: item.ProductType, Tags: item.Tags, ImageIDs: item.ImageIDs, Name: &item.Title, Slug: &item.Slug, Type: &item.Type, Description: &item.Description, ShortDescription: &item.Excerpt, Status: &item.Status, SKU: &item.SKU, RegularPrice: &item.Regular, SalePrice: &item.Sale, ManageStock: &managed, StockStatus: &item.StockStatus, Backorders: &item.Backorders, Virtual: &virtual, Weight: &item.Weight, Dimensions: &products.Dimensions{Width: item.Width, Height: item.Height, Length: item.Length}}
	// A receipt means the merchant controls publication, even when a changed
	// source refreshes the product before we can evaluate variation limits.
	if target != 0 && item.Type == "variable" {
		in.Status = nil
	}
	if item.Tax != "" {
		in.TaxStatus = &item.Tax
	}
	if managed && item.Stock != "" {
		n, err := strconv.Atoi(item.Stock.String())
		if err != nil {
			return 0, err
		}
		in.StockQuantity = &n
	}
	var err error
	in.SEOTitle, in.SEODescription, err = SEOMetadata(item.SEO)
	if err != nil {
		return 0, err
	}
	return products.ImportProduct(ctx, tx, store, target, in)
}

func SEOMetadata(raw json.RawMessage) (*string, *string, error) {
	if len(raw) == 0 || raw[0] != '{' {
		return nil, nil, nil
	}
	var fields map[string]string
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, nil, err
	}
	first := func(keys ...string) *string {
		for _, key := range keys {
			if value := fields[key]; value != "" {
				return &value
			}
		}
		return nil
	}
	return first("_yoast_wpseo_title", "rank_math_title", "title"), first("_yoast_wpseo_metadesc", "rank_math_description", "description"), nil
}

func WriteVariation(ctx context.Context, tx pgx.Tx, store uuid.UUID, parent, target int64, raw json.RawMessage) (int64, error) {
	var item struct {
		wooProduct
		Options map[string]string
	}
	if err := json.Unmarshal(raw, &item); err != nil {
		return 0, err
	}
	status := "private"
	if item.Status == "publish" {
		status = "publish"
	}
	v := products.HistoricalVariant{Title: item.Title, Status: status, SKU: item.SKU, Regular: item.Regular, Sale: item.Sale, Managed: item.Managed == "yes", StockStatus: item.StockStatus, Backorders: item.Backorders}
	if v.Managed && item.Stock != "" {
		n, err := strconv.Atoi(item.Stock.String())
		if err != nil {
			return 0, err
		}
		v.Quantity = &n
	}
	for _, name := range slices.Sorted(maps.Keys(item.Options)) {
		v.SelectedOptions = append(v.SelectedOptions, products.SelectedOptionInput{Name: name, Value: item.Options[name]})
	}
	return products.ImportVariant(ctx, tx, store, parent, target, v)
}
