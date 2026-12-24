package products

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/products"
	platformhttp "tabcommerce.io/platform/http"
)

// Distinct route DTO: nested value objects retain the product field validation.
type BatchProductPatch products.ProductInput

// File assignment is confined to individual Admin product writes.
func (BatchProductPatch) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	delete(s.Properties, "digital")
	return s
}

type batchEditInput struct {
	Body struct {
		Items []struct {
			ID      int64             `json:"id" minimum:"1"`
			Product BatchProductPatch `json:"product"`
		} `json:"items" minItems:"1" maxItems:"100"`
	}
}
type BatchProductOutcome struct {
	ID      int64  `json:"id"`
	Status  string `json:"status" enum:"saved,unchanged,failed,unknown"`
	Message string `json:"message"`
}
type batchEditOutput struct {
	Body platformhttp.Envelope[struct {
		Rows []BatchProductOutcome `json:"rows"`
	}]
}

func (h *Handler) registerBatch(api huma.API) {
	h.registerCSV(api)
	huma.Register(api, huma.Operation{OperationID: "readProductBatch", Method: http.MethodPost, Path: "/api/v1/products/batch-read", Summary: "Read selected products for editing and export", Tags: []string{"products"}}, h.batchRead)
	huma.Register(api, huma.Operation{OperationID: "batchEditProducts", Method: http.MethodPost, Path: "/api/v1/products/batch-edit", Summary: "Edit selected product fields in one Woo batch", Description: "One outcome per input row. Quantities are refused. Unknown outcomes require reading current Woo data before another write; never automatically retried.", Tags: []string{"products"}, Errors: []int{422, 503, 504}}, h.batchEdit)
}
func (h *Handler) batchEdit(ctx context.Context, in *batchEditInput) (*batchEditOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]products.BatchEditItem, len(in.Body.Items))
	for i, item := range in.Body.Items {
		items[i] = products.BatchEditItem{ID: item.ID, Product: products.ProductInput(item.Product)}
	}
	result, err := h.products.BatchEdit(ctx, actor, items)
	if err != nil {
		return nil, mapError(err)
	}
	out := &batchEditOutput{}
	out.Body.Data.Rows = make([]BatchProductOutcome, len(result.Rows))
	for i, row := range result.Rows {
		out.Body.Data.Rows[i] = BatchProductOutcome{ID: row.ID, Status: row.Status, Message: row.Message}
	}
	return out, nil
}

type batchReadInput struct {
	Body struct {
		IDs []int64 `json:"ids" minItems:"1" maxItems:"100" uniqueItems:"true"`
	}
}
type BatchProduct products.Product
type batchReadOutput struct {
	Body platformhttp.Envelope[[]BatchProduct]
}

func (h *Handler) batchRead(ctx context.Context, in *batchReadInput) (*batchReadOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := h.products.BatchRead(ctx, store, in.Body.IDs)
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]BatchProduct, len(rows))
	for i, row := range rows {
		out[i] = BatchProduct(row)
	}
	return &batchReadOutput{Body: platformhttp.Data(out)}, nil
}
