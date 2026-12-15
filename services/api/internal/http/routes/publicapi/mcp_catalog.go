package publicapi

import (
	"context"
	"errors"

	"tabcommerce.io/api/internal/modules/content/command"
	"tabcommerce.io/api/internal/modules/products"
	platformhttp "tabcommerce.io/platform/http"
)

func productSnapshot(p products.Product) any {
	return platformhttp.Data(struct {
		products.Product
		Version string `json:"version"`
	}{p, p.SnapshotVersion()})
}

type MCPProductVersion struct {
	ProductID int64  `json:"product_id" minimum:"1"`
	Expected  string `json:"expected_version" pattern:"^[0-9a-f]{64}$" doc:"Version from get_product."`
}

type productEdit struct {
	MCPProductVersion
	Name           *string   `json:"name,omitempty" minLength:"1" maxLength:"200"`
	Slug           *string   `json:"slug,omitempty" pattern:"^[a-z0-9-]{1,200}$"`
	Vendor         *string   `json:"vendor,omitempty" maxLength:"200"`
	ProductType    *string   `json:"product_type,omitempty" maxLength:"200"`
	Description    *string   `json:"description,omitempty" maxLength:"100000"`
	Short          *string   `json:"short_description,omitempty" maxLength:"20000"`
	SEOTitle       *string   `json:"seo_title,omitempty" maxLength:"200"`
	SEODescription *string   `json:"seo_description,omitempty" maxLength:"500"`
	SKU            *string   `json:"sku,omitempty" maxLength:"100"`
	Regular        *string   `json:"regular_price,omitempty" pattern:"^[0-9]+([.][0-9]{1,6})?$"`
	Sale           *string   `json:"sale_price,omitempty" pattern:"^([0-9]+([.][0-9]{1,6})?)?$" doc:"Empty clears the sale price."`
	Featured       *bool     `json:"featured,omitempty"`
	Virtual        *bool     `json:"virtual,omitempty"`
	Weight         *string   `json:"weight,omitempty" pattern:"^([0-9]+([.][0-9]+)?)?$"`
	Tags           *[]string `json:"tags,omitempty" maxItems:"50" uniqueItems:"true"`
	ImageIDs       *[]int64  `json:"image_ids,omitempty" maxItems:"50" uniqueItems:"true" doc:"Ordered library image IDs. First is the main image."`
}

type publication struct {
	MCPProductVersion
	Status string `json:"status" enum:"active,draft,archived"`
	Online bool   `json:"online_store"`
}

func (h *Handler) editProduct(ctx context.Context, v MCPProductVersion, patch products.ProductInput) (any, error) {
	row, err := h.products.UpdateAt(ctx, actor(ctx), v.ProductID, patch, v.Expected)
	if err != nil {
		return nil, mapError(err)
	}
	return productSnapshot(row), nil
}

func (h *Handler) mcpCatalog(tools map[string]mcpTool) {
	h.mcpVariants(tools)
	bindTool(tools, "update_product", "integrationUpdateProduct", "Confirm edits to a product. Send changed fields only. Tags and images replace the full list. Live prices change immediately. Use update_variations for variable product prices.", changeExisting, func(ctx context.Context, in productEdit) (any, error) {
		patch := products.ProductInput{Name: in.Name, Slug: in.Slug, Vendor: in.Vendor, ProductType: in.ProductType, Description: in.Description, ShortDescription: in.Short, SEOTitle: in.SEOTitle, SEODescription: in.SEODescription, SKU: in.SKU, RegularPrice: in.Regular, SalePrice: in.Sale, Featured: in.Featured, Weight: in.Weight, Virtual: in.Virtual, Tags: in.Tags, ImageIDs: in.ImageIDs}
		if patch == (products.ProductInput{}) {
			return nil, invalidEdit()
		}
		return h.editProduct(ctx, in.MCPProductVersion, patch)
	})
	bindTool(tools, "set_product_publication", "integrationUpdateProduct", "Confirm publishing, hiding, archiving or restoring a product. Active plus online_store true makes it public.", changeExisting, func(ctx context.Context, in publication) (any, error) {
		return h.editProduct(ctx, in.MCPProductVersion, products.ProductInput{Publication: &products.ProductPublication{Status: in.Status, OnlineStore: in.Online}})
	})
}

func invalidEdit() error {
	return platformhttp.NewHumaError(422, "invalid_change", "Check the requested changes.")
}

type newVariant struct {
	MCPDraftKey
	MCPProductVersion
	products.NativeVariationInput
}
type variantPatch struct {
	ID      int64   `json:"id" minimum:"1"`
	SKU     *string `json:"sku,omitempty" maxLength:"100"`
	Regular *string `json:"regular_price,omitempty" pattern:"^[0-9]+([.][0-9]{1,6})?$"`
	Sale    *string `json:"sale_price,omitempty" pattern:"^([0-9]+([.][0-9]{1,6})?)?$"`
	ImageID *int64  `json:"image_id,omitempty" minimum:"0"`
	Status  *string `json:"status,omitempty" enum:"publish,private"`
	Weight  *string `json:"weight,omitempty" pattern:"^([0-9]+([.][0-9]+)?)?$"`
}
type variantBatch struct {
	ProductID  int64          `json:"product_id" minimum:"1"`
	Expected   string         `json:"expected_version" pattern:"^[0-9a-f]{64}$" doc:"Top-level version from list_variations."`
	Variations []variantPatch `json:"variations" minItems:"1" maxItems:"100" nullable:"false"`
}
type stockChange struct {
	ProductID   int64               `json:"product_id" minimum:"1"`
	VariationID int64               `json:"variation_id,omitempty" minimum:"1"`
	Expected    products.StockState `json:"expected"`
	Next        products.StockState `json:"next"`
}

func (h *Handler) mcpVariants(tools map[string]mcpTool) {
	bindTool(tools, "create_variation", "integrationUpdateVariations", "Confirm adding a variant of an existing variable product. Use get_product for its version and option choices.", liveCreate, func(ctx context.Context, in newVariant) (any, error) {
		v, err := h.products.CreateVariationAt(command.WithKey(ctx, in.scoped(ctx)), actor(ctx), in.ProductID, in.NativeVariationInput, in.Expected)
		if err != nil {
			return nil, mapError(err)
		}
		return platformhttp.Data(v), nil
	})
	bindTool(tools, "update_variations", "integrationUpdateVariations", "Confirm price, SKU, visibility or image changes for up to 100 variants. Inspect variations and failed separately. Never replay a partial batch.", changeExisting, func(ctx context.Context, in variantBatch) (any, error) {
		input := products.VariationsChange{ExpectedVersion: in.Expected}
		for _, v := range in.Variations {
			if v == (variantPatch{ID: v.ID}) {
				return nil, invalidEdit()
			}
			input.Update = append(input.Update, products.VariationInput{ID: v.ID, SKU: v.SKU, RegularPrice: v.Regular, SalePrice: v.Sale, ImageID: v.ImageID, Status: v.Status, Weight: v.Weight})
		}
		out, err := h.products.ChangeVariations(ctx, actor(ctx), in.ProductID, input)
		if errors.Is(err, products.ErrVariationsInvalid) {
			return nil, invalidEdit()
		}
		if err != nil {
			return nil, mapError(err)
		}
		return platformhttp.Data(out), nil
	})
	bindTool(tools, "set_stock_state", "integrationSetInventory", "Confirm changing tracking or availability. Compare with list_inventory. Use null quantity when untracked. Turning tracking off clears balances.", changeExisting, func(ctx context.Context, in stockChange) (any, error) {
		row, err := h.products.SetStockState(ctx, actor(ctx), in.ProductID, in.VariationID, in.Expected, in.Next)
		if err != nil {
			return nil, mapError(err)
		}
		return platformhttp.Data(row), nil
	})
}
