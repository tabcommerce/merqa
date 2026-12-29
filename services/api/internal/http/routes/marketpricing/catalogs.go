package marketpricing

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"net/http"
	"tabcommerce.io/api/internal/http/identity"
	markets "tabcommerce.io/api/internal/modules/marketpricing"
	platformhttp "tabcommerce.io/platform/http"
)

type catalogsOutput struct {
	Body platformhttp.Envelope[CatalogSettings]
}
type saveCatalogsInput struct{ Body SaveCatalogsInput }
type catalogPricesInput struct {
	Catalog    string  `path:"catalog_id" pattern:"^[a-z][a-z0-9-]{0,47}$"`
	ProductIDs []int64 `query:"product_ids" required:"true" minItems:"1" maxItems:"100"`
}
type catalogPricesOutput struct {
	Body platformhttp.Envelope[CatalogPrices]
}
type saveCatalogPricesInput struct {
	Catalog string `path:"catalog_id" pattern:"^[a-z][a-z0-9-]{0,47}$"`
	Body    struct {
		RequestKey      uuid.UUID           `json:"request_key"`
		ExpectedVersion string              `json:"expected_version" minLength:"1" maxLength:"64"`
		Prices          []CatalogPricePatch `json:"prices" minItems:"1" maxItems:"100"`
	}
}

func (h *Handler) registerCatalogs(api huma.API) {
	tags := []string{"catalogs"}
	const companyLocations = "/api/v1/catalogs/{catalog_id}/company-locations"
	errs := []int{400, 401, 403, 404, 409, 422, 502, 503, 504}
	huma.Register(api, huma.Operation{OperationID: "getCatalogs", Method: http.MethodGet, Path: "/api/v1/catalogs", Summary: "Catalogs and their market assignments", Tags: tags, Errors: errs}, h.catalogs)
	huma.Register(api, huma.Operation{OperationID: "saveCatalogs", Method: http.MethodPut, Path: "/api/v1/catalogs", Summary: "Replace catalog definitions and assignments", Tags: tags, Errors: errs}, h.saveCatalogs)
	huma.Register(api, huma.Operation{OperationID: "getCatalogPrices", Method: http.MethodGet, Path: "/api/v1/catalogs/{catalog_id}/prices", Summary: "Catalog product and variant fixed prices", Tags: tags, Errors: errs}, h.catalogPrices)
	huma.Register(api, huma.Operation{OperationID: "saveCatalogPrices", Method: http.MethodPut, Path: "/api/v1/catalogs/{catalog_id}/prices", Summary: "Set or clear catalog fixed prices", Tags: tags, Errors: errs}, h.saveCatalogPrices)
	huma.Register(api, huma.Operation{OperationID: "getCatalogCompanyLocations", Method: http.MethodGet, Path: companyLocations, Summary: "Find company locations and their catalog assignments", Tags: tags, Errors: errs}, h.catalogCompanyLocations)
	huma.Register(api, huma.Operation{OperationID: "saveCatalogCompanyLocations", Method: http.MethodPut, Path: companyLocations, Summary: "Assign or remove one catalog for selected company locations", Tags: tags, Errors: errs}, h.saveCatalogCompanyLocations)
}
func (h *Handler) catalogs(ctx context.Context, _ *struct{}) (*catalogsOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Catalogs(ctx, store)
	if err != nil {
		return nil, priceListError(err)
	}
	var counts map[string]int64
	if identity.Permit(ctx, "customers.read") == nil {
		counts, err = h.service.CatalogCompanyLocationCounts(ctx)
		if err != nil {
			return nil, priceListError(err)
		}
	}
	return &catalogsOutput{Body: platformhttp.Data(catalogsDTO(out, counts))}, nil
}
func (h *Handler) saveCatalogs(ctx context.Context, in *saveCatalogsInput) (*catalogsOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.SaveCatalogs(ctx, actor, markets.SaveCatalogsInput{ExpectedVersion: in.Body.ExpectedVersion, Catalogs: mapDTO(in.Body.Catalogs, func(x CatalogInput) markets.Catalog { return markets.Catalog(x) })})
	if err != nil {
		return nil, priceListError(err)
	}
	return &catalogsOutput{Body: platformhttp.Data(catalogsDTO(out, nil))}, nil
}
func (h *Handler) catalogPrices(ctx context.Context, in *catalogPricesInput) (*catalogPricesOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.CatalogPrices(ctx, store, in.Catalog, in.ProductIDs)
	if err != nil {
		return nil, priceListError(err)
	}
	return &catalogPricesOutput{Body: platformhttp.Data(catalogPricesDTO(out))}, nil
}
func (h *Handler) saveCatalogPrices(ctx context.Context, in *saveCatalogPricesInput) (*catalogPricesOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.SaveCatalogPrices(ctx, actor, in.Catalog, in.Body.ExpectedVersion, in.Body.RequestKey, mapDTO(in.Body.Prices, catalogPriceInput))
	if err != nil {
		return nil, priceListError(err)
	}
	return &catalogPricesOutput{Body: platformhttp.Data(catalogPricesDTO(out))}, nil
}

type catalogCompanyLocationsOutput struct {
	Body platformhttp.Envelope[CatalogCompanyLocations]
}
type saveCatalogCompanyLocationsOutput struct {
	Body platformhttp.Envelope[CatalogCompanyLocationsUpdated]
}

func (h *Handler) catalogCompanyLocations(ctx context.Context, in *catalogCompanyLocationsInput) (*catalogCompanyLocationsOutput, error) {
	if err := identity.Permit(ctx, "customers.read"); err != nil {
		return nil, err
	}
	page, err := h.service.CatalogCompanyLocations(ctx, in.Catalog, in.Query, in.After, in.AssignedOnly)
	if err != nil {
		return nil, priceListError(err)
	}
	data := CatalogCompanyLocations{Version: page.Version, HasMore: page.HasMore, TotalAssigned: page.TotalAssigned, Nodes: mapDTO(page.Nodes, func(x markets.CatalogCompanyLocation) CatalogCompanyLocation { return CatalogCompanyLocation(x) })}
	return &catalogCompanyLocationsOutput{Body: platformhttp.Data(data)}, nil
}

func (h *Handler) saveCatalogCompanyLocations(ctx context.Context, in *saveCatalogCompanyLocationsInput) (*saveCatalogCompanyLocationsOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	for _, permission := range []string{"markets.read", "customers.read", "customers.write"} {
		if err := identity.Permit(ctx, permission); err != nil {
			return nil, err
		}
	}
	changes := mapDTO(in.Body.Changes, func(change CatalogCompanyLocationChange) markets.CatalogCompanyLocationChange {
		return markets.CatalogCompanyLocationChange(change)
	})
	updated, err := h.service.SaveCatalogCompanyLocations(ctx, actor, in.Catalog, in.Body.ExpectedVersion, changes)
	if err != nil {
		return nil, priceListError(err)
	}
	return &saveCatalogCompanyLocationsOutput{Body: platformhttp.Data(CatalogCompanyLocationsUpdated{Updated: updated})}, nil
}
