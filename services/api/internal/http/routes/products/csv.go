package products

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"net/http"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/products"
	platformhttp "tabcommerce.io/platform/http"
)

type csvPreviewInput struct {
	Body struct {
		CSV string `json:"csv" minLength:"1" maxLength:"1048576"`
	}
}
type ProductCSVRow struct {
	Line    int               `json:"line"`
	ID      int64             `json:"id"`
	Product BatchProductPatch `json:"product"`
	Issues  []string          `json:"issues"`
}
type ProductCSVPreview struct {
	Valid   bool            `json:"valid"`
	Columns []string        `json:"columns"`
	Rows    []ProductCSVRow `json:"rows"`
}
type csvPreviewOutput struct {
	Body platformhttp.Envelope[ProductCSVPreview]
}
type csvApplyInput struct {
	Body struct {
		Key string `json:"key" format:"uuid"`
		CSV string `json:"csv" minLength:"1" maxLength:"1048576"`
	}
}
type ProductCSVOutcome products.CSVOutcome
type csvApplyOutput struct {
	Body platformhttp.Envelope[[]ProductCSVOutcome]
}
type csvExportOutput struct {
	Body platformhttp.Envelope[struct {
		Filename string `json:"filename"`
		CSV      string `json:"csv"`
	}]
}

func (h *Handler) registerCSV(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "previewProductCSV", Method: http.MethodPost, Path: "/api/v1/products/csv/preview", Summary: "Validate product CSV before import", Tags: []string{"products"}}, h.previewCSV)
	huma.Register(api, huma.Operation{OperationID: "applyProductCSV", Method: http.MethodPost, Path: "/api/v1/products/csv/apply", Summary: "Apply a validated CSV with a stable operation key", Tags: []string{"products"}}, h.applyCSV)
	huma.Register(api, huma.Operation{OperationID: "exportProductCSV", Method: http.MethodPost, Path: "/api/v1/products/csv/export", Summary: "Export up to 100 selected products", Tags: []string{"products"}}, h.exportCSV)
}
func (h *Handler) previewCSV(ctx context.Context, in *csvPreviewInput) (*csvPreviewOutput, error) {
	if _, err := identity.Actor(ctx); err != nil {
		return nil, err
	}
	p, err := products.PreviewCSV(in.Body.CSV)
	if err != nil {
		return nil, mapError(err)
	}
	out := ProductCSVPreview{Valid: p.Valid, Columns: p.Columns, Rows: make([]ProductCSVRow, len(p.Rows))}
	for i, r := range p.Rows {
		out.Rows[i] = ProductCSVRow{Line: r.Line, ID: r.ID, Product: BatchProductPatch(r.Product), Issues: r.Issues}
	}
	return &csvPreviewOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) applyCSV(ctx context.Context, in *csvApplyInput) (*csvApplyOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	result, err := h.products.ApplyCSV(ctx, actor, in.Body.Key, in.Body.CSV)
	if err != nil {
		return nil, mapError(err)
	}
	rows := make([]ProductCSVOutcome, len(result))
	for i, r := range result {
		rows[i] = ProductCSVOutcome(r)
	}
	return &csvApplyOutput{Body: platformhttp.Data(rows)}, nil
}
func (h *Handler) exportCSV(ctx context.Context, in *batchReadInput) (*csvExportOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := h.products.BatchRead(ctx, store, in.Body.IDs)
	if err != nil {
		return nil, mapError(err)
	}
	if len(rows) != len(in.Body.IDs) {
		return nil, mapError(products.ErrNotFound)
	}
	csv, err := products.ExportCSV(rows)
	if err != nil {
		return nil, err
	}
	out := &csvExportOutput{}
	out.Body.Data.Filename = "products.csv"
	out.Body.Data.CSV = csv
	return out, nil
}
