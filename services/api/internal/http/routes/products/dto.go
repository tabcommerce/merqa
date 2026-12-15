package products

import (
	"tabcommerce.io/api/internal/modules/products"
	platformhttp "tabcommerce.io/platform/http"
)

// Route-owned transport types; nested product value objects retain validation.
type Product products.Product
type ProductInput products.ProductInput

type listInput struct {
	Vendor      string `query:"vendor" maxLength:"200"`
	ProductType string `query:"product_type" maxLength:"200"`
	Lifecycle   string `query:"lifecycle" enum:"active,draft,archived"`
	Page        int    `query:"page" minimum:"1" default:"1"`
	PerPage     int    `query:"per_page" minimum:"1" maximum:"100" default:"25"`
	Q           string `query:"q" maxLength:"200"`
	Status      string `query:"status" enum:"publish,draft,pending,private"`
	Brand       int64  `query:"brand" minimum:"0" doc:"Woo brand ID"`
	Tag         int64  `query:"tag" minimum:"0" doc:"Woo product tag ID"`
	StockStatus string `query:"stock_status" enum:"instock,outofstock,onbackorder"`
}

type listOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[products.ProductSummary]]
}

type idPath struct {
	ID int64 `path:"product_id" minimum:"1"`
}

type productOutput struct {
	Body platformhttp.Envelope[Product]
}

type createdOutput struct {
	Status int
	Body   platformhttp.Envelope[Product]
}

type CreateProductInput struct {
	ProductInput
	Variations     []products.NewVariation `json:"variations,omitempty" minItems:"1" maxItems:"2048" doc:"One row for each variation option combination"`
	IdempotencyKey string                  `json:"idempotency_key,omitempty" pattern:"^[A-Za-z0-9_-]{16,100}$" doc:"Required with variations. Bridge v2 also requires a key for simple creates, here or in X-Merqa-Idempotency-Key. Reuse for retries of the same save."`
}

type createInput struct {
	Body CreateProductInput
}

type updateInput struct {
	ID   int64 `path:"product_id" minimum:"1"`
	Body struct {
		Product ProductInput `json:"product"`
	}
}

type inventoryInput struct {
	ID   int64 `path:"product_id" minimum:"1"`
	Body struct {
		VariationID      int64 `json:"variation_id,omitempty" minimum:"0" doc:"The variation to adjust; omit for the product, or for variants sharing the product's stock"`
		ExpectedQuantity int   `json:"expected_quantity" minimum:"-1000000" maximum:"1000000" doc:"The quantity as read"`
		Quantity         int   `json:"quantity" minimum:"-1000000" maximum:"1000000"`
	}
}

type inventoryOutput struct {
	Body platformhttp.Envelope[products.InventoryLevel]
}

type stockStateInput struct {
	ID   int64 `path:"product_id" minimum:"1"`
	Body struct {
		VariationID int64               `json:"variation_id,omitempty" minimum:"0"`
		Expected    products.StockState `json:"expected_state"`
		State       products.StockState `json:"state"`
	}
}
type stockStateOutput struct {
	Body platformhttp.Envelope[products.StockState]
}

type variationsOutput struct {
	Body platformhttp.Envelope[[]products.Variation]
}

type updateVariationsInput struct {
	ID   int64 `path:"product_id" minimum:"1"`
	Body struct {
		Create     *products.NativeVariationInput `json:"create,omitempty" doc:"Create one native variation. Exclusive with variations/delete. Send a stable X-Merqa-Idempotency-Key. Stock is set separately."`
		Variations []products.VariationInput      `json:"variations,omitempty" maxItems:"100" doc:"Variant updates; only the fields given change"`
		Delete     []int64                        `json:"delete,omitempty" maxItems:"100" uniqueItems:"true" doc:"Variation IDs of this product to delete permanently"`
	}
}

type changeVariationsOutput struct {
	Body platformhttp.Envelope[products.VariationsResult]
}

type generateInput struct {
	ID   int64 `path:"product_id" minimum:"1"`
	Body struct {
		RegularPrice string `json:"regular_price,omitempty" pattern:"^(\\d+(\\.\\d{1,6})?)?$" doc:"Price for the new variations"`
	}
}

type generateOutput struct {
	Body platformhttp.Envelope[struct {
		Created int `json:"created"`
	}]
}

type termsOutput struct {
	Body platformhttp.Envelope[[]products.ProductTerm]
}
