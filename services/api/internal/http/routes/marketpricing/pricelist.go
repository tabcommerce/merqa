package marketpricing

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	markets "tabcommerce.io/api/internal/modules/marketpricing"
	platformhttp "tabcommerce.io/platform/http"
)

const (
	// The decoded file is still capped at 2 MiB. Allow for CSV escaping or base64.
	priceFileBodyLimit = 3*markets.MaxPriceListBytes + 4096

	// 5,000 versioned rows with 20 tiers and four-decimal amounts can exceed
	// 6 MiB even in compact JSON. Reserve extra space for the apply token and key.
	priceListBodyLimit  = 8 << 20
	priceApplyBodyLimit = priceListBodyLimit + 4096
)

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
	huma.Register(api, huma.Operation{OperationID: "resolveCatalogPriceList", Method: http.MethodPost, Path: "/api/v1/catalogs/{catalog_id}/prices/resolve", Summary: "Resolve a CSV or Excel price file to a versioned preview without writing", Tags: tags, Errors: errs, MaxBodyBytes: priceFileBodyLimit}, h.resolvePriceList)
	huma.Register(api, huma.Operation{OperationID: "previewCatalogPriceList", Method: http.MethodPost, Path: "/api/v1/catalogs/{catalog_id}/prices/preview", Summary: "Validate a structured price list and show each row's price and availability change; writes nothing", Tags: tags, Errors: errs, MaxBodyBytes: priceListBodyLimit}, h.previewPriceList)
	huma.Register(api, huma.Operation{OperationID: "applyCatalogPriceList", Method: http.MethodPost, Path: "/api/v1/catalogs/{catalog_id}/prices/apply", Summary: "Apply a previewed price list in batches", Tags: tags, Errors: errs, MaxBodyBytes: priceApplyBodyLimit}, h.applyPriceList)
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
	out, err := h.service.PreviewCatalogPriceList(ctx, store, in.Catalog, priceListInput(in.Body, uuid.Nil))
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
	out, err := h.service.ApplyCatalogPriceList(ctx, actor, in.Catalog, priceListInput(in.Body.CatalogPriceListSource, in.Body.RequestKey), in.Body.PreviewToken)
	if err != nil {
		return nil, priceListError(err)
	}
	return &priceListOutput{Body: platformhttp.Data(priceListDTO(out))}, nil
}

type CatalogPriceFile struct {
	ExpectedVersion string `json:"expected_version" minLength:"1" maxLength:"64"`
	CSV             string `json:"csv,omitempty"`
	XLSX            []byte `json:"xlsx,omitempty"`
}
type priceFileInput struct {
	Catalog string `path:"catalog_id" pattern:"^[a-z][a-z0-9-]{0,47}$"`
	Body    CatalogPriceFile
}
type CatalogPriceResolution struct {
	Source  *CatalogPriceListSource `json:"source,omitempty" doc:"Versioned source to apply, present only for a valid file"`
	Preview CatalogPriceListResult  `json:"preview"`
}
type priceFileOutput struct {
	Body platformhttp.Envelope[CatalogPriceResolution]
}

func (h *Handler) resolvePriceList(ctx context.Context, in *priceFileInput) (*priceFileOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	preview, list, err := h.service.ResolveCatalogPriceList(ctx, store, in.Catalog, markets.PriceListInput{ExpectedVersion: in.Body.ExpectedVersion, CSV: in.Body.CSV, XLSX: in.Body.XLSX})
	if err != nil {
		return nil, priceListError(err)
	}
	out := CatalogPriceResolution{Preview: priceListDTO(preview)}
	if list != nil {
		rows := make([]CatalogPriceListRow, len(list.Rows))
		for i, r := range list.Rows {
			tiers := make([]CatalogPriceBreak, len(r.QuantityPrices))
			for j, t := range r.QuantityPrices {
				tiers[j] = CatalogPriceBreak{MinimumQuantity: t.MinimumQuantity, Price: t.Price}
			}
			rows[i] = CatalogPriceListRow{SaleItemID: r.SaleItemID, ExpectedPriceVersion: r.ExpectedPriceVersion, Price: r.Price, CompareAtPrice: r.CompareAtPrice, QuantityPrices: tiers}
		}
		out.Source = &CatalogPriceListSource{ExpectedVersion: in.Body.ExpectedVersion, List: CatalogPriceList{Fields: list.Fields, Rows: rows}}
	}
	return &priceFileOutput{Body: platformhttp.Data(out)}, nil
}
