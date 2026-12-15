package marketpricing

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	markets "tabcommerce.io/api/internal/modules/marketpricing"
	platformhttp "tabcommerce.io/platform/http"
)

// A JSON-escaped CSV can grow; a 5,000-row structured list stays well below this.
const priceListBodyLimit = 3*markets.MaxPriceListBytes + 4096

type priceListExportInput struct {
	Catalog string `path:"catalog_id" pattern:"^[a-z][a-z0-9-]{0,47}$"`
	Scope   string `query:"scope" enum:"all,included,priced" default:"all" doc:"all: every priceable item, the excluded ones with Published FALSE; included: only what the catalog's markets can buy; priced: only items with catalog prices"`
	Format  string `query:"format" enum:"csv,xlsx" default:"csv" doc:"csv, or an Excel workbook (xlsx) with the same columns"`
}
type priceListExportOutput struct {
	Body platformhttp.Envelope[CatalogPriceListExport]
}
type priceListPreviewInput struct {
	Catalog string `path:"catalog_id" pattern:"^[a-z][a-z0-9-]{0,47}$"`
	Body    CatalogPriceListSource
}
type priceListApplyInput struct {
	Catalog string `path:"catalog_id" pattern:"^[a-z][a-z0-9-]{0,47}$"`
	Body    CatalogPriceListApply
}
type priceListOutput struct {
	Body platformhttp.Envelope[CatalogPriceListResult]
}

func (h *Handler) registerPriceLists(api huma.API) {
	tags := []string{"catalogs"}
	errs := []int{400, 401, 403, 404, 409, 422, 502, 503, 504}
	huma.Register(api, huma.Operation{OperationID: "exportCatalogPriceList", Method: http.MethodGet, Path: "/api/v1/catalogs/{catalog_id}/prices/export", Summary: "Export a catalog's products, availability and prices as a CSV or Excel workbook", Tags: tags, Errors: errs}, h.exportPriceList)
	huma.Register(api, huma.Operation{OperationID: "previewCatalogPriceList", Method: http.MethodPost, Path: "/api/v1/catalogs/{catalog_id}/prices/preview", Summary: "Validate a price list (CSV, Excel or bulk edit) and show each row's price and availability change; writes nothing", Tags: tags, Errors: errs, MaxBodyBytes: priceListBodyLimit}, h.previewPriceList)
	huma.Register(api, huma.Operation{OperationID: "applyCatalogPriceList", Method: http.MethodPost, Path: "/api/v1/catalogs/{catalog_id}/prices/apply", Summary: "Apply a previewed price list in batches", Tags: tags, Errors: errs, MaxBodyBytes: priceListBodyLimit}, h.applyPriceList)
}

func priceListError(err error) error {
	var invalid *markets.PriceListError
	switch {
	case errors.As(err, &invalid):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "invalid_price_list", invalid.Message)
	case errors.Is(err, markets.ErrPriceListStale):
		return platformhttp.NewHumaError(http.StatusConflict, "price_list_stale", "Catalog prices or settings changed since this preview. Preview again before applying.")
	case errors.Is(err, markets.ErrCatalogMissing):
		return platformhttp.NewHumaError(http.StatusNotFound, "not_found", "This catalog may have been deleted.")
	case errors.Is(err, markets.ErrCatalogLegacyRoute):
		return platformhttp.NewHumaError(http.StatusServiceUnavailable, "catalog_use_editor", "Use the Catalogs editor for this store.")
	}
	return wooerr.Map(err)
}

func (h *Handler) exportPriceList(ctx context.Context, in *priceListExportInput) (*priceListExportOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.ExportCatalogPriceList(ctx, store, in.Catalog, in.Scope, in.Format)
	if err != nil {
		return nil, priceListError(err)
	}
	return &priceListExportOutput{Body: platformhttp.Data(CatalogPriceListExport(out))}, nil
}

func (h *Handler) previewPriceList(ctx context.Context, in *priceListPreviewInput) (*priceListOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.PreviewCatalogPriceList(ctx, store, in.Catalog, priceListInput(in.Body.CSV, in.Body.XLSX, in.Body.List))
	if err != nil {
		return nil, priceListError(err)
	}
	return &priceListOutput{Body: platformhttp.Data(priceListDTO(out))}, nil
}

func (h *Handler) applyPriceList(ctx context.Context, in *priceListApplyInput) (*priceListOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.ApplyCatalogPriceList(ctx, actor, in.Catalog, priceListInput(in.Body.CSV, in.Body.XLSX, in.Body.List), in.Body.PreviewToken)
	if err != nil {
		return nil, priceListError(err)
	}
	return &priceListOutput{Body: platformhttp.Data(priceListDTO(out))}, nil
}
