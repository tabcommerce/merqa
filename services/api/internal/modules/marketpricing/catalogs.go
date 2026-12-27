package marketpricing

import (
	"context"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/audit"
)

// Catalog is a reusable set of product availability and prices.
type Catalog struct {
	ID                     string                    `json:"id" pattern:"^[a-z][a-z0-9-]{0,47}$"`
	Name                   string                    `json:"name" minLength:"1" maxLength:"80"`
	Currency               string                    `json:"currency" pattern:"^[A-Z]{3}$"`
	CurrencyDecimals       int                       `json:"currency_decimals" minimum:"0" maximum:"4"`
	PriceAdjustmentPercent float64                   `json:"price_adjustment_percent" minimum:"-50" maximum:"100"`
	IncludeCompareAtPrice  bool                      `json:"include_compare_at_price" default:"true"`
	Selection              string                    `json:"selection" enum:"all,selected"`
	ProductIDs             []int64                   `json:"product_ids" maxItems:"5000" uniqueItems:"true" doc:"Excluded parent product IDs for all; included parent product IDs for selected"`
	ExcludedVariants       []CatalogVariantExclusion `json:"excluded_variants,omitempty" maxItems:"5000" doc:"Variants left out of products the catalog includes; a variant is sold only when its product and itself are both in the catalog"`
	MarketIDs              []string                  `json:"market_ids" maxItems:"50" uniqueItems:"true"`
}

// CatalogVariantExclusion leaves some variants of an included product out of the catalog.
type CatalogVariantExclusion struct {
	ProductID  int64   `json:"product_id" minimum:"1"`
	VariantIDs []int64 `json:"variant_ids" minItems:"1" maxItems:"5000" uniqueItems:"true"`
}

type CatalogSettings struct {
	Version  string    `json:"version"`
	Catalogs []Catalog `json:"catalogs"`
}
type SaveCatalogsInput struct {
	ExpectedVersion string    `json:"expected_version" minLength:"1" maxLength:"64"`
	Catalogs        []Catalog `json:"catalogs" maxItems:"100"`
}
type CatalogQuantityPrice struct {
	MinimumQuantity int    `json:"minimum_quantity" minimum:"2" maximum:"999"`
	Price           string `json:"price" pattern:"^[0-9]{1,12}(\\.[0-9]{1,4})?$"`
}
type CatalogPrice struct {
	SaleItemID        uuid.UUID               `json:"sale_item_id"`
	PriceVersion      string                  `json:"price_version"`
	QuantityPrices    *[]CatalogQuantityPrice `json:"quantity_prices,omitempty" maxItems:"20"`
	ProductID         int64                   `json:"product_id" minimum:"1"`
	Price             *string                 `json:"price" nullable:"true" pattern:"^[0-9]{1,12}(\\.[0-9]{1,4})?$"`
	CompareAtPrice    *string                 `json:"compare_at_price" nullable:"true" pattern:"^[0-9]{1,12}(\\.[0-9]{1,4})?$"`
	PreserveCompareAt bool                    `json:"-"`
}
type CatalogPrices struct {
	Catalog string         `json:"catalog"`
	Prices  []CatalogPrice `json:"prices"`
}

func (s *Service) Catalogs(ctx context.Context, store uuid.UUID) (CatalogSettings, error) {
	return s.pgCatalogs(ctx, store)
}
func (s *Service) SaveCatalogs(ctx context.Context, a audit.Actor, in SaveCatalogsInput) (CatalogSettings, error) {
	before, out, err := s.savePGCatalogs(ctx, a, in)
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "catalogs.update", ResourceType: "catalogs", Request: in.Catalogs, Before: before.Catalogs, After: out.Catalogs}, err)
	return out, err
}
func (s *Service) CatalogPrices(ctx context.Context, store uuid.UUID, catalog string, ids []int64) (CatalogPrices, error) {
	return s.pgCatalogPrices(ctx, store, catalog, ids)
}
func (s *Service) SaveCatalogPrices(ctx context.Context, a audit.Actor, catalog, version string, key uuid.UUID, prices []CatalogPrice) (CatalogPrices, error) {
	var out CatalogPrices
	var err error
	out, err = s.savePGCatalogPrices(ctx, a, catalog, version, key, prices)
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "catalog_prices.update", ResourceType: "catalog", ResourceID: catalog, Request: prices, After: out.Prices}, err)
	return out, err
}
