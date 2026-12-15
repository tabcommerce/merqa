package marketpricing

import (
	"encoding/json"

	module "tabcommerce.io/api/internal/modules/marketpricing"
)

type MarketPrice struct {
	ProductID int64   `json:"product_id" minimum:"1"`
	Price     *string `json:"price" pattern:"^[0-9]{1,12}(\\.[0-9]{1,4})?$" doc:"Fixed price in the market currency; null converts the shop price"`
}

type MarketPrices struct {
	Market string        `json:"market"`
	Prices []MarketPrice `json:"prices"`
}

type Catalog struct {
	ID                     string                           `json:"id" pattern:"^[a-z][a-z0-9-]{0,47}$"`
	Name                   string                           `json:"name" minLength:"1" maxLength:"80"`
	Currency               string                           `json:"currency" pattern:"^[A-Z]{3}$"`
	CurrencyDecimals       int                              `json:"currency_decimals" minimum:"0" maximum:"4"`
	PriceAdjustmentPercent float64                          `json:"price_adjustment_percent" minimum:"-50" maximum:"100"`
	IncludeCompareAtPrice  bool                             `json:"include_compare_at_price" default:"true"`
	Selection              string                           `json:"selection" enum:"all,selected"`
	ProductIDs             []int64                          `json:"product_ids" maxItems:"5000" uniqueItems:"true" doc:"Excluded parent product IDs for all; included parent product IDs for selected"`
	ExcludedVariants       []module.CatalogVariantExclusion `json:"excluded_variants,omitempty" maxItems:"5000" doc:"Variants left out of products the catalog includes; a variant is sold only when its product and itself are both in the catalog"`
	MarketIDs              []string                         `json:"market_ids" maxItems:"50" uniqueItems:"true"`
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
	QuantityPrices *[]CatalogQuantityPrice `json:"quantity_prices,omitempty" maxItems:"20"`
	ProductID      int64                   `json:"product_id" minimum:"1"`
	Price          *string                 `json:"price" nullable:"true" pattern:"^[0-9]{1,12}(\\.[0-9]{1,4})?$"`
	CompareAtPrice *string                 `json:"compare_at_price" nullable:"true" pattern:"^[0-9]{1,12}(\\.[0-9]{1,4})?$"`
}

type CatalogPricePatch struct {
	CatalogPrice
	CompareAtPrice    *string `json:"compare_at_price" required:"false" nullable:"true" pattern:"^[0-9]{1,12}(\\.[0-9]{1,4})?$"`
	preserveCompareAt bool
}

func (v *CatalogPricePatch) UnmarshalJSON(raw []byte) error {
	var fields struct {
		*CatalogPrice
		CompareAt json.RawMessage `json:"compare_at_price"`
	}
	fields.CatalogPrice = &v.CatalogPrice
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	v.preserveCompareAt = len(fields.CompareAt) == 0
	if !v.preserveCompareAt {
		return json.Unmarshal(fields.CompareAt, &v.CompareAtPrice)
	}
	return nil
}

type CatalogPrices struct {
	Catalog string         `json:"catalog"`
	Prices  []CatalogPrice `json:"prices"`
}

func mapDTO[A, B any](values []A, convert func(A) B) []B {
	if values == nil {
		return nil
	}
	out := make([]B, len(values))
	for i, v := range values {
		out[i] = convert(v)
	}
	return out
}
func pricesDTO(v module.MarketPrices) MarketPrices {
	return MarketPrices{Market: v.Market, Prices: mapDTO(v.Prices, func(x module.MarketPrice) MarketPrice { return MarketPrice(x) })}
}
func catalogsDTO(v module.CatalogSettings) CatalogSettings {
	return CatalogSettings{Version: v.Version, Catalogs: mapDTO(v.Catalogs, func(x module.Catalog) Catalog { return Catalog(x) })}
}
func catalogPricesDTO(v module.CatalogPrices) CatalogPrices {
	return CatalogPrices{Catalog: v.Catalog, Prices: mapDTO(v.Prices, catalogPriceDTO)}
}

func catalogPriceDTO(v module.CatalogPrice) CatalogPrice {
	out := CatalogPrice{ProductID: v.ProductID, Price: v.Price, CompareAtPrice: v.CompareAtPrice}
	if v.QuantityPrices != nil {
		values := mapDTO(*v.QuantityPrices, func(x module.CatalogQuantityPrice) CatalogQuantityPrice { return CatalogQuantityPrice(x) })
		out.QuantityPrices = &values
	}
	return out
}
func catalogPriceInput(v CatalogPricePatch) module.CatalogPrice {
	out := module.CatalogPrice{ProductID: v.ProductID, Price: v.Price, CompareAtPrice: v.CompareAtPrice, PreserveCompareAt: v.preserveCompareAt}
	if v.QuantityPrices != nil {
		values := mapDTO(*v.QuantityPrices, func(x CatalogQuantityPrice) module.CatalogQuantityPrice { return module.CatalogQuantityPrice(x) })
		out.QuantityPrices = &values
	}
	return out
}

// Catalog price lists (packages/contracts/catalog-price-lists.md). Input rows
// carry no format tags: the markets module validates them per row so the
// preview can show every problem, the same way for CSV and bulk edits.
type CatalogPriceBreak struct {
	MinimumQuantity int    `json:"minimum_quantity"`
	Price           string `json:"price" maxLength:"32"`
}
type CatalogPriceListRow struct {
	ProductID      int64               `json:"product_id,omitempty" minimum:"0" doc:"Simple product or variation ID; wins over sku"`
	SKU            string              `json:"sku,omitempty" maxLength:"100"`
	Price          *string             `json:"price,omitempty" nullable:"true" maxLength:"32" doc:"Null or absent clears the fixed price when price is in fields"`
	CompareAtPrice *string             `json:"compare_at_price,omitempty" nullable:"true" maxLength:"32"`
	QuantityPrices []CatalogPriceBreak `json:"quantity_prices,omitempty" maxItems:"100"`
	Published      *bool               `json:"published,omitempty" doc:"With published in fields: true includes the item, false excludes it (a variant only itself); absent keeps it"`
}
type CatalogPriceList struct {
	Fields []string              `json:"fields" minItems:"1" maxItems:"4" uniqueItems:"true" enum:"price,compare_at_price,quantity_prices,published" doc:"What the list changes; unlisted values are kept"`
	Rows   []CatalogPriceListRow `json:"rows" minItems:"1" maxItems:"5000"`
}
type CatalogPriceListSource struct {
	CSV  string            `json:"csv,omitempty" maxLength:"2097152" doc:"A catalog price list CSV file"`
	XLSX []byte            `json:"xlsx,omitempty" maxLength:"2796204" doc:"A catalog price list Excel workbook (.xlsx, base64, at most 2 MiB); the first sheet is read"`
	List *CatalogPriceList `json:"list,omitempty" doc:"A structured price list (bulk edit); send exactly one of csv, xlsx or list"`
}
type CatalogPriceListApply struct {
	CSV          string            `json:"csv,omitempty" maxLength:"2097152"`
	XLSX         []byte            `json:"xlsx,omitempty" maxLength:"2796204"`
	List         *CatalogPriceList `json:"list,omitempty"`
	PreviewToken string            `json:"preview_token" minLength:"64" maxLength:"64" doc:"Token of the preview being confirmed"`
}
type CatalogPriceListSummary struct {
	Rows      int `json:"rows"`
	Ready     int `json:"ready"`
	Unchanged int `json:"unchanged"`
	Invalid   int `json:"invalid"`
	Saved     int `json:"saved"`
	Failed    int `json:"failed"`
	Unknown   int `json:"unknown"`
	Skipped   int `json:"skipped"`
}
type CatalogPriceListOutcome struct {
	Line      int           `json:"line" doc:"CSV line, or 1-based row of a structured list"`
	ProductID int64         `json:"product_id"`
	SKU       string        `json:"sku"`
	Product   string        `json:"product"`
	Variant   string        `json:"variant"`
	Status    string        `json:"status" enum:"ready,unchanged,invalid,saved,failed,unknown,skipped"`
	Issues    []string      `json:"issues"`
	Warnings  []string      `json:"warnings"`
	Message   string        `json:"message,omitempty"`
	Before    *CatalogPrice `json:"before,omitempty"`
	After     *CatalogPrice `json:"after,omitempty"`
	// Whether the item is in the catalog now, and after the row (absent for an invalid row).
	IncludedBefore bool  `json:"included_before"`
	IncludedAfter  *bool `json:"included_after,omitempty"`
}
type CatalogPriceListResult struct {
	Catalog  string                    `json:"catalog"`
	Valid    bool                      `json:"valid"`
	Token    string                    `json:"token" doc:"Send as preview_token to apply exactly this preview; empty after apply"`
	Fields   []string                  `json:"fields"`
	Warnings []string                  `json:"warnings"`
	Summary  CatalogPriceListSummary   `json:"summary"`
	Rows     []CatalogPriceListOutcome `json:"rows"`
}
type CatalogPriceListExport struct {
	Format   string `json:"format" enum:"csv,xlsx"`
	CSV      string `json:"csv,omitempty" doc:"The CSV file when format is csv"`
	XLSX     []byte `json:"xlsx,omitempty" doc:"The Excel workbook (base64) when format is xlsx"`
	Rows     int    `json:"rows"`
	Filename string `json:"filename"`
}

func priceListInput(csv string, xlsx []byte, list *CatalogPriceList) module.PriceListInput {
	if list == nil {
		return module.PriceListInput{CSV: csv, XLSX: xlsx}
	}
	rows := make([]module.PriceListRow, len(list.Rows))
	for i, r := range list.Rows {
		tiers := make([]module.CatalogQuantityPrice, len(r.QuantityPrices))
		for j, t := range r.QuantityPrices {
			tiers[j] = module.CatalogQuantityPrice{MinimumQuantity: t.MinimumQuantity, Price: t.Price}
		}
		rows[i] = module.PriceListRow{Line: i + 1, ProductID: r.ProductID, SKU: r.SKU, Price: r.Price, CompareAtPrice: r.CompareAtPrice, QuantityPrices: tiers, Published: r.Published}
	}
	return module.PriceListInput{CSV: csv, XLSX: xlsx, List: &module.PriceList{Fields: list.Fields, Rows: rows}}
}

func priceListDTO(v module.PriceListResult) CatalogPriceListResult {
	rows := make([]CatalogPriceListOutcome, len(v.Rows))
	for i, r := range v.Rows {
		out := CatalogPriceListOutcome{Line: r.Line, ProductID: r.ProductID, SKU: r.SKU, Product: r.Product, Variant: r.Variant, Status: r.Status, Issues: nonNil(r.Issues), Warnings: nonNil(r.Warnings), Message: r.Message, IncludedBefore: r.IncludedBefore, IncludedAfter: r.IncludedAfter}
		if r.Before != nil {
			before := catalogPriceDTO(*r.Before)
			out.Before = &before
		}
		if r.After != nil {
			after := catalogPriceDTO(*r.After)
			out.After = &after
		}
		rows[i] = out
	}
	return CatalogPriceListResult{Catalog: v.Catalog, Valid: v.Valid, Token: v.Token, Fields: nonNil(v.Fields), Warnings: nonNil(v.Warnings), Summary: CatalogPriceListSummary(v.Summary), Rows: rows}
}

func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
