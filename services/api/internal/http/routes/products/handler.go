package products

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	"tabcommerce.io/api/internal/modules/products"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct {
	products *products.Service
}

func NewHandler(svc *products.Service) *Handler {
	return &Handler{products: svc}
}

const wooErrors = "Woo errors: 503 woo_not_connected, 504 woo_unreachable, 422 woo_rejected."

func (h *Handler) Register(api huma.API) {
	h.registerDownloads(api)
	h.registerDiscovery(api)
	h.registerOrganization(api)
	h.registerQuery(api)
	h.registerBatch(api)
	h.registerInventoryList(api)
	tags := []string{"products"}
	errs := []int{http.StatusNotFound, http.StatusUnprocessableEntity, http.StatusServiceUnavailable, http.StatusGatewayTimeout}
	huma.Register(api, huma.Operation{
		OperationID: "listProducts", Method: http.MethodGet, Path: "/api/v1/products",
		Summary: "List products, newest first", Description: wooErrors, Tags: tags, Errors: errs,
	}, h.list)
	huma.Register(api, huma.Operation{
		OperationID: "createProduct", Method: http.MethodPost, Path: "/api/v1/products",
		Summary: "Create a product", Description: "409 inventory_locked when stock fields are supplied while inventory updates are disabled in Settings; omit them to use Woo defaults.", Tags: tags, DefaultStatus: http.StatusCreated, Errors: append(errs, http.StatusConflict),
	}, h.create)
	huma.Register(api, huma.Operation{
		OperationID: "getProduct", Method: http.MethodGet, Path: "/api/v1/products/{product_id}",
		Summary: "Get a product", Tags: tags, Errors: errs,
	}, h.get)
	huma.Register(api, huma.Operation{
		OperationID: "updateProduct", Method: http.MethodPatch, Path: "/api/v1/products/{product_id}",
		Summary:     "Update a product",
		Description: "Only the fields in product change; the later write wins (PRD FR-05). stock_quantity is refused with 422 stock_quantity_not_editable: adjust stock with the inventory route. 409 inventory_locked when stock fields are supplied while inventory updates are disabled in Settings.",
		Tags:        tags, Errors: append(errs, http.StatusConflict),
	}, h.update)
	huma.Register(api, huma.Operation{
		OperationID: "trashProduct", Method: http.MethodDelete, Path: "/api/v1/products/{product_id}",
		Summary: "Move a product to the trash", Description: "Restorable from the WordPress trash.",
		Tags: tags, DefaultStatus: http.StatusNoContent, Errors: errs,
	}, h.trash)
	huma.Register(api, huma.Operation{
		OperationID: "setProductInventory", Method: http.MethodPost, Path: "/api/v1/products/{product_id}/inventory",
		Summary: "Adjust a tracked stock quantity",
		Description: "Sets quantity if the stock is still expected_quantity, atomically against sales (PRD FR-05). " +
			"409 inventory_locked when inventory updates are disabled in Settings. " +
			"409 inventory_changed carries current_quantity when it changed since it was read; nothing is written. " +
			"A variant sharing the product's stock is refused with 422; adjust the product. 422 woo_rejected when the product does not track quantity.",
		Tags: tags, Errors: append(errs, http.StatusConflict),
	}, h.setInventory)
	huma.Register(api, huma.Operation{OperationID: "setProductStockState", Method: http.MethodPost, Path: "/api/v1/products/{product_id}/inventory/state", Summary: "Compare and set the complete stock mode, status and quantity", Tags: tags, Errors: append(errs, http.StatusConflict)}, h.setStockState)
	huma.Register(api, huma.Operation{
		OperationID: "listVariations", Method: http.MethodGet, Path: "/api/v1/products/{product_id}/variations",
		Summary: "List a variable product's variations", Tags: tags, Errors: errs,
	}, h.variations)
	huma.Register(api, huma.Operation{
		OperationID: "updateVariations", Method: http.MethodPatch, Path: "/api/v1/products/{product_id}/variations",
		Summary:     "Update and delete variations",
		Description: "One Woo batch of 1–100 updates and deletes, each variant at most once; only the fields given change. Deletes are permanent and limited to this product's variations. Every variant comes back saved, deleted or failed (a partial outcome is a 200); nothing is retried. Variations carry no quantity: adjust stock with the inventory route. 409 inventory_locked when stock fields are supplied while inventory updates are disabled in Settings.",
		Tags:        tags, Errors: append(errs, http.StatusConflict),
	}, h.updateVariations)
	huma.Register(api, huma.Operation{
		OperationID: "generateVariations", Method: http.MethodPost, Path: "/api/v1/products/{product_id}/variations/generate",
		Summary: "Create the missing variations", Description: "One variation for every combination of the product's options that has none.",
		Tags: tags, Errors: errs,
	}, h.generate)
	huma.Register(api, huma.Operation{
		OperationID: "listTags", Method: http.MethodGet, Path: "/api/v1/product-tags",
		Summary: "The most used product tags", Tags: tags, Errors: errs,
	}, h.tags)
}

func (h *Handler) list(ctx context.Context, in *listInput) (*listOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	rows, res, err := h.products.List(ctx, storeID, products.ListQuery{
		Vendor: in.Vendor, ProductType: in.ProductType, Page: in.Page, PerPage: in.PerPage, Search: in.Q, Status: in.Status, Lifecycle: in.Lifecycle, Brand: in.Brand, Tag: in.Tag, StockStatus: in.StockStatus,
	})
	if err != nil {
		return nil, mapError(err)
	}
	return &listOutput{Body: platformhttp.List(rows, wooerr.PageInfo(in.Page, res))}, nil
}

// Linking an entry must not turn a catalog-only write into an entry lookup.
func permitOptionLinks(ctx context.Context, options *[]products.ProductOptionInput) error {
	if options != nil {
		for _, o := range *options {
			for _, v := range o.Values {
				if v.SwatchHex != "" || v.SwatchImageID != 0 {
					if err := identity.Permit(ctx, "content.write"); err != nil {
						return err
					}
					if v.SwatchImageID != 0 {
						if err := identity.Permit(ctx, "files.read"); err != nil {
							return err
						}
					}
				}
				if v.MetaobjectID != nil || v.StandardColor != "" || v.SwatchHex != "" {
					if err := identity.Permit(ctx, "content.read"); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func (h *Handler) create(ctx context.Context, in *createInput) (*createdOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	if in.Body.Name == nil {
		return nil, platformhttp.NewHumaError(http.StatusUnprocessableEntity, "unprocessable_entity", "validation failed",
			platformhttp.ErrorDetail{Field: "body.name", Message: "Enter a name"})
	}
	if len(in.Body.Variations) > 0 && in.Body.IdempotencyKey == "" {
		return nil, platformhttp.NewHumaError(422, "invalid_request", "Supply a key for this save.", platformhttp.ErrorDetail{Field: "body.idempotency_key", Message: "Required with variations."})
	}
	if err := permitOptionLinks(ctx, in.Body.ProductInput.Options); err != nil {
		return nil, err
	}
	p, err := h.products.CreateWithVariations(ctx, actor, products.ProductInput(in.Body.ProductInput), in.Body.Variations, in.Body.IdempotencyKey)
	if err != nil {
		return nil, mapError(err)
	}
	return &createdOutput{Status: http.StatusCreated, Body: platformhttp.Data(Product(p))}, nil
}

func (h *Handler) get(ctx context.Context, in *idPath) (*productOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	p, err := h.products.Get(ctx, storeID, in.ID)
	if err != nil {
		return nil, mapError(err)
	}
	return &productOutput{Body: platformhttp.Data(Product(p))}, nil
}

func (h *Handler) update(ctx context.Context, in *updateInput) (*productOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	if err := permitOptionLinks(ctx, in.Body.Product.Options); err != nil {
		return nil, err
	}
	p, err := h.products.Update(ctx, actor, in.ID, products.ProductInput(in.Body.Product))
	if err != nil {
		return nil, mapError(err)
	}
	return &productOutput{Body: platformhttp.Data(Product(p))}, nil
}

func (h *Handler) trash(ctx context.Context, in *idPath) (*struct{}, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	return nil, mapError(h.products.Trash(ctx, actor, in.ID))
}

func (h *Handler) setInventory(ctx context.Context, in *inventoryInput) (*inventoryOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	level, err := h.products.SetInventory(ctx, actor, in.ID, in.Body.VariationID, in.Body.ExpectedQuantity, in.Body.Quantity)
	if err != nil {
		return nil, mapError(err)
	}
	return &inventoryOutput{Body: platformhttp.Data(level)}, nil
}

func (h *Handler) setStockState(ctx context.Context, in *stockStateInput) (*stockStateOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	state, err := h.products.SetStockState(ctx, actor, in.ID, in.Body.VariationID, in.Body.Expected, in.Body.State)
	if err != nil {
		return nil, mapError(err)
	}
	return &stockStateOutput{Body: platformhttp.Data(state)}, nil
}

func (h *Handler) variations(ctx context.Context, in *idPath) (*variationsOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := h.products.Variations(ctx, storeID, in.ID)
	if err != nil {
		return nil, mapError(err)
	}
	return &variationsOutput{Body: platformhttp.Data(rows)}, nil
}

func (h *Handler) updateVariations(ctx context.Context, in *updateVariationsInput) (*changeVariationsOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	change := products.VariationsChange{Update: in.Body.Variations, Delete: in.Body.Delete}
	if err := identity.Permit(ctx, change.Permission()); err != nil {
		return nil, err
	}
	if in.Body.Create != nil {
		if len(change.Update)+len(change.Delete) != 0 {
			return nil, mapError(products.ErrVariationsInvalid)
		}
		row, err := h.products.CreateNativeVariation(ctx, actor, in.ID, *in.Body.Create)
		if err != nil {
			return nil, mapError(err)
		}
		return &changeVariationsOutput{Body: platformhttp.Data(products.VariationsResult{Saved: []products.Variation{row}, Deleted: []int64{}, Failed: []products.VariationFailure{}})}, nil
	}
	res, err := h.products.ChangeVariations(ctx, actor, in.ID, change)
	if err != nil {
		return nil, mapError(err)
	}
	return &changeVariationsOutput{Body: platformhttp.Data(res)}, nil
}

func (h *Handler) generate(ctx context.Context, in *generateInput) (*generateOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	n, err := h.products.GenerateVariations(ctx, actor, in.ID, in.Body.RegularPrice)
	if err != nil {
		return nil, mapError(err)
	}
	out := &generateOutput{}
	out.Body.Data.Created = n
	return out, nil
}

func (h *Handler) tags(ctx context.Context, _ *struct{}) (*termsOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := h.products.Tags(ctx, storeID)
	if err != nil {
		return nil, mapError(err)
	}
	return &termsOutput{Body: platformhttp.Data(rows)}, nil
}

func mapError(err error) error {
	var partial *products.PartialError
	switch {
	case errors.As(err, &partial):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "variants_partly_saved", partial.Error())
	case errors.Is(err, products.ErrDeliveryPeriod):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "delivery_period_invalid", err.Error())
	case errors.Is(err, products.ErrMeasurement):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "unit_measurement_invalid", err.Error())
	case errors.Is(err, products.ErrCSVInvalid):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "csv_invalid", err.Error())
	case errors.Is(err, products.ErrVariationsInvalid):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "variations_invalid", err.Error())
	case errors.Is(err, products.ErrBatchInvalid):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "batch_invalid", err.Error())
	case errors.Is(err, products.ErrNotFound):
		return platformhttp.NewHumaError(http.StatusNotFound, "product_not_found", err.Error())
	case errors.Is(err, products.ErrNotEditable):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "product_not_editable", err.Error())
	case errors.Is(err, products.ErrStockOnUpdate):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "stock_quantity_not_editable", err.Error(),
			platformhttp.ErrorDetail{Field: "body.product.stock_quantity", Message: err.Error()})
	case errors.Is(err, products.ErrTypeChange):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "type_change_not_supported", err.Error())
	}
	return wooerr.Map(err)
}
