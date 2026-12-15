package publicapi

import (
	"context"
	"crypto/sha256"
	"fmt"

	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/content/command"
	"tabcommerce.io/api/internal/modules/products"
	platformhttp "tabcommerce.io/platform/http"
)

type MCPDraftKey struct {
	Key string `json:"idempotency_key" minLength:"16" maxLength:"64" pattern:"^[A-Za-z0-9_-]+$" doc:"Generate a fresh UUID per request. Reuse only for an identical retry."`
}

func (in MCPDraftKey) scoped(ctx context.Context) string {
	return fmt.Sprintf("mcp_%x", sha256.Sum256([]byte(admission(ctx).ID.String()+"/"+in.Key)))
}

type productDraft struct {
	Options []products.ProductOptionInput `json:"options,omitempty" minItems:"1" maxItems:"3" doc:"Include for a variable product, then create one variation per selection."`
	MCPDraftKey
	Name           string `json:"name" minLength:"1" maxLength:"200"`
	SKU            string `json:"sku,omitempty" maxLength:"100"`
	Price          string `json:"regular_price,omitempty" pattern:"^[0-9]+([.][0-9]{1,6})?$" doc:"Decimal string in store currency."`
	Description    string `json:"description,omitempty" maxLength:"100000"`
	SEOTitle       string `json:"seo_title,omitempty" maxLength:"200"`
	SEODescription string `json:"seo_description,omitempty" maxLength:"500"`
}

type collectionDraft struct {
	MCPDraftKey
	Title   string `json:"title" minLength:"1" maxLength:"200"`
	Content string `json:"content,omitempty" maxLength:"200000"`
}

type inventoryChange struct {
	VariationID      int64 `json:"variation_id,omitempty" minimum:"1" doc:"When supplied, product_id is the parent."`
	ProductID        int64 `json:"product_id" minimum:"1" doc:"Stock owner ID from list_inventory."`
	ExpectedQuantity int   `json:"expected_quantity" minimum:"-1000000" maximum:"1000000"`
	Quantity         int   `json:"quantity" minimum:"-1000000" maximum:"1000000" doc:"Absolute new quantity, not a delta."`
}

type membershipChange struct {
	ProductIDs      []int64 `json:"product_ids" minItems:"1" maxItems:"100" uniqueItems:"true" nullable:"false"`
	CollectionID    int64   `json:"collection_id" minimum:"1"`
	ExpectedVersion string  `json:"expected_version" minLength:"1" maxLength:"64"`
	Included        bool    `json:"included"`
}

type tagChange struct {
	CustomerID      string   `json:"customer_id" minLength:"4" maxLength:"400" pattern:"^[A-Za-z0-9_-]+$"`
	ExpectedVersion string   `json:"expected_version" pattern:"^[a-f0-9]{64}$"`
	Add             []string `json:"add" maxItems:"20" nullable:"false"`
	Remove          []string `json:"remove" maxItems:"20" nullable:"false"`
}

func (h *Handler) mcpWrites(tools map[string]mcpTool) {
	bindTool(tools, "create_product_draft", "integrationCreateProduct", "Create a draft product. Specify option names and values for a variable product. Reuse the key for identical retries.", createOnce, func(ctx context.Context, in productDraft) (any, error) {
		p := ProductInput{Name: &in.Name, Status: new("draft"), SKU: &in.SKU, RegularPrice: &in.Price, Description: &in.Description, SEOTitle: &in.SEOTitle, SEODescription: &in.SEODescription}
		if len(in.Options) > 0 {
			p.Options = &in.Options
			p.Type = new("variable")
		}
		out, err := h.createProduct(command.WithKey(ctx, in.scoped(ctx)), &createProductInput{Body: p})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "create_hidden_collection", "integrationCreateCollection", "Create an empty, unpublished manual collection.", createOnce, func(ctx context.Context, in collectionDraft) (any, error) {
		var req createCollectionInput
		req.Body.IdempotencyKey = in.scoped(ctx)
		req.Body.Entry = CollectionInput{Title: in.Title, Content: in.Content, Status: "draft", Collection: content.CollectionSettings{Mode: "manual", ProductIDs: []int64{}}}
		out, err := h.createCollection(ctx, &req)
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "set_inventory", "integrationSetInventory", "Confirm live stock change. Compare with the last read quantity. Re-read after conflicts.", changeExisting, func(ctx context.Context, in inventoryChange) (any, error) {
		if in.VariationID != 0 {
			level, err := h.products.SetInventory(ctx, actor(ctx), in.ProductID, in.VariationID, in.ExpectedQuantity, in.Quantity)
			if err != nil {
				return nil, mapError(err)
			}
			return platformhttp.Data(level), nil
		}
		req := setInventoryInput{ID: in.ProductID}
		req.Body.ExpectedQuantity, req.Body.Quantity = in.ExpectedQuantity, in.Quantity
		out, err := h.setInventory(ctx, &req)
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "set_collection_membership", "integrationSetProductCollection", "Confirm adding or removing up to 100 products in a manual collection. Use the current version from get_collection.", changeExisting, func(ctx context.Context, in membershipChange) (any, error) {
		out, err := h.products.SetCollectionBatch(ctx, actor(ctx), products.CollectionBatch{
			ProductIDs: in.ProductIDs, CollectionID: in.CollectionID, ExpectedVersion: in.ExpectedVersion, Included: in.Included,
		})
		if err != nil {
			return nil, mapError(err)
		}
		return platformhttp.Data(out), nil
	})
	bindTool(tools, "update_customer_tags", "integrationUpdateCustomerTags", "Confirm profile tag changes at the last observed version. Supply empty arrays for unchanged sides.", changeExisting, func(ctx context.Context, in tagChange) (any, error) {
		req := updateCustomerTagsInput{ID: in.CustomerID}
		req.Body.ExpectedVersion, req.Body.Add, req.Body.Remove = in.ExpectedVersion, in.Add, in.Remove
		_, err := h.updateCustomerTags(ctx, &req)
		return platformhttp.Data(map[string]bool{"updated": true}), err
	})
}
