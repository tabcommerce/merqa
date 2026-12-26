package products

import "tabcommerce.io/domain/downloads"

// ProductTerm is a brand or tag.
type ProductTerm struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count,omitempty"`
}

type ProductImage struct {
	ID  int64  `json:"id"`
	Src string `json:"src"`
	Alt string `json:"alt"`
}

type Dimensions struct {
	Length string `json:"length" pattern:"^(\\d+(\\.\\d+)?)?$"`
	Width  string `json:"width" pattern:"^(\\d+(\\.\\d+)?)?$"`
	Height string `json:"height" pattern:"^(\\d+(\\.\\d+)?)?$"`
}

type ProductOption struct {
	ID       int64                `json:"id"`
	Name     string               `json:"name"`
	Position int                  `json:"position"`
	Values   []ProductOptionValue `json:"values"`
}
type ProductOptionValue struct {
	MetaobjectID string `json:"metaobject_id,omitempty"`
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	HasVariants  bool   `json:"has_variants"`
}
type ProductOptionInput struct {
	ID       int64                     `json:"id,omitempty" minimum:"1"`
	Name     string                    `json:"name" minLength:"1" maxLength:"100"`
	Position int                       `json:"position,omitempty" minimum:"1" maximum:"3"`
	Values   []ProductOptionValueInput `json:"values" minItems:"1" maxItems:"100"`
}
type ProductOptionValueInput struct {
	SwatchHex     string `json:"swatch_hex,omitempty" pattern:"^#[0-9a-fA-F]{6}$" doc:"Save a reusable color entry for this value."`
	SwatchImageID int64  `json:"swatch_image_id,omitempty" minimum:"1" doc:"Optional store image for a patterned color."`

	StandardColor string  `json:"standard_color,omitempty" enum:"black,white,gray,navy,blue,green,red,pink,purple,yellow,orange,brown,beige,silver,gold"`
	MetaobjectID  *string `json:"metaobject_id,omitempty" pattern:"^([1-9][0-9]{0,18})?$" doc:"Active entry ID. Empty string disconnects it, omission keeps the current link."`
	ID            int64   `json:"id,omitempty" minimum:"1"`
	Name          string  `json:"name" minLength:"1" maxLength:"255"`
}

// ProductSummary is one row of the product list.
type ProductSummary struct {
	Slug        string             `json:"slug,omitempty"`
	Vendor      string             `json:"vendor"`
	ProductType string             `json:"product_type"`
	Publication ProductPublication `json:"publication"`

	ID              int64         `json:"id"`
	Name            string        `json:"name"`
	Status          string        `json:"status" enum:"publish,draft,pending,private,future,trash"`
	Type            string        `json:"type" doc:"simple, variable, grouped, external, or a plugin's type"`
	SKU             string        `json:"sku"`
	Price           string        `json:"price" doc:"Current price, decimal; for variable products the lowest"`
	RegularPrice    string        `json:"regular_price"`
	SalePrice       string        `json:"sale_price"`
	StockStatus     string        `json:"stock_status" enum:"instock,outofstock,onbackorder"`
	ManageStock     bool          `json:"manage_stock"`
	StockQuantity   *int          `json:"stock_quantity" nullable:"true"`
	Image           *ProductImage `json:"image,omitempty"`
	Brands          []ProductTerm `json:"brands"`
	VariationsCount int           `json:"variations_count"`
	DateModified    string        `json:"date_modified" doc:"date_modified_gmt, for display"`
}

// Product is the full editable product.
type ProductCustomizationField struct {
	Key       string `json:"key" pattern:"^[a-z][a-z0-9_-]{0,39}$"`
	Label     string `json:"label" minLength:"1" maxLength:"100"`
	Type      string `json:"type" enum:"text,textarea,checkbox,file"`
	Required  bool   `json:"required"`
	MaxLength int    `json:"max_length" minimum:"1" maximum:"500"`
}

type Product struct {
	Category         string                   `json:"category,omitempty"`
	PriceInformation *ProductPriceInformation `json:"price_information,omitempty"`
	DeliveryPeriods  []DeliveryPeriod         `json:"delivery_periods,omitempty" maxItems:"32"`
	UnitMeasurement  *UnitMeasurement         `json:"unit_measurement,omitempty"`
	Vendor           string                   `json:"vendor"`
	ProductType      string                   `json:"product_type"`
	Publication      ProductPublication       `json:"publication"`

	CustomizationFields []ProductCustomizationField `json:"customization_fields,omitempty"`
	ID                  int64                       `json:"id"`
	Name                string                      `json:"name"`
	Slug                string                      `json:"slug"`
	Permalink           string                      `json:"permalink"`
	Status              string                      `json:"status" enum:"publish,draft,pending,private,future,trash"`
	Type                string                      `json:"type"`
	Editable            bool                        `json:"editable" doc:"false for product types the Admin only shows (grouped, external, plugin types); edit those in wp-admin"`
	Featured            bool                        `json:"featured"`
	CatalogVisibility   string                      `json:"catalog_visibility" enum:"visible,catalog,search,hidden"`
	Description         string                      `json:"description" doc:"HTML"`
	ShortDescription    string                      `json:"short_description" doc:"HTML"`
	SEOTitle            string                      `json:"seo_title" doc:"Search title override; empty uses product name"`
	SEODescription      string                      `json:"seo_description" doc:"Search description override; empty uses product description"`
	TemplateSuffix      string                      `json:"template_suffix" doc:"Theme template: the suffix of templates/product.<suffix>.json the storefront renders it with; empty uses the default product template"`
	SKU                 string                      `json:"sku"`
	Price               string                      `json:"price"`
	RegularPrice        string                      `json:"regular_price"`
	SalePrice           string                      `json:"sale_price"`
	TaxStatus           string                      `json:"tax_status" enum:"taxable,shipping,none"`
	ManageStock         bool                        `json:"manage_stock"`
	StockQuantity       *int                        `json:"stock_quantity" nullable:"true"`
	StockStatus         string                      `json:"stock_status" enum:"instock,outofstock,onbackorder"`
	Backorders          string                      `json:"backorders" enum:"no,notify,yes"`
	Virtual             bool                        `json:"virtual"`
	Weight              string                      `json:"weight"`
	Dimensions          Dimensions                  `json:"dimensions"`
	Brands              []ProductTerm               `json:"brands"`
	Tags                []ProductTerm               `json:"tags"`
	Images              []ProductImage              `json:"images"`
	Options             []ProductOption             `json:"options"`
	VariationIDs        []int64                     `json:"variation_ids"`
	TotalSales          int                         `json:"total_sales"`
	DateCreated         string                      `json:"date_created"`
	DateModified        string                      `json:"date_modified" doc:"date_modified_gmt, for display"`
}

type SelectedOption struct {
	OptionID int64  `json:"option_id"`
	Name     string `json:"name"`
	ValueID  int64  `json:"value_id"`
	Value    string `json:"value"`
}
type SelectedOptionInput struct {
	OptionID int64  `json:"option_id,omitempty" minimum:"1"`
	Name     string `json:"name,omitempty" maxLength:"100"`
	ValueID  int64  `json:"value_id,omitempty" minimum:"1"`
	Value    string `json:"value,omitempty" maxLength:"255"`
}

type Variation struct {
	PriceInformation     *ProductPriceInformation `json:"price_information,omitempty"`
	DeliveryPeriods      []DeliveryPeriod         `json:"delivery_periods,omitempty" maxItems:"32"`
	UnitMeasurement      *UnitMeasurement         `json:"unit_measurement,omitempty"`
	StockManagedByParent bool                     `json:"stock_managed_by_parent" doc:"Inventory comes from the variable product; manage_stock is false"`
	Virtual              bool                     `json:"virtual"`
	Dimensions           Dimensions               `json:"dimensions" doc:"Raw overrides; empty strings inherit the parent"`
	Backorders           string                   `json:"backorders" enum:"no,notify,yes"`
	ID                   int64                    `json:"id"`
	SelectedOptions      []SelectedOption         `json:"selected_options"`
	Status               string                   `json:"status" enum:"publish,private"`
	SKU                  string                   `json:"sku"`
	Price                string                   `json:"price"`
	RegularPrice         string                   `json:"regular_price"`
	SalePrice            string                   `json:"sale_price"`
	ManageStock          bool                     `json:"manage_stock" doc:"false also when stock is managed on the parent product"`
	StockQuantity        *int                     `json:"stock_quantity" nullable:"true"`
	StockStatus          string                   `json:"stock_status" enum:"instock,outofstock,onbackorder"`
	Weight               string                   `json:"weight"`
	Image                *ProductImage            `json:"image,omitempty"`
	DateModified         string                   `json:"date_modified"`
}

// ProductInput is a create or a partial update: omitted fields are left as they are.
type ProductInput struct {
	Digital         *downloads.DigitalAssignment `json:"digital,omitempty"`
	Category        *string                      `json:"category,omitempty" pattern:"^([a-z][a-z0-9_]{0,63})?$"`
	DeliveryPeriods *[]DeliveryPeriod            `json:"delivery_periods,omitempty" maxItems:"32"`
	UnitMeasurement *UnitMeasurement             `json:"unit_measurement,omitempty"`
	Vendor          *string                      `json:"vendor,omitempty" maxLength:"200"`
	ProductType     *string                      `json:"product_type,omitempty" maxLength:"200"`
	Publication     *ProductPublication          `json:"publication,omitempty"`

	CustomizationFields *[]ProductCustomizationField `json:"customization_fields,omitempty" maxItems:"20"`
	Name                *string                      `json:"name,omitempty" minLength:"1" maxLength:"200"`
	Slug                *string                      `json:"slug,omitempty" maxLength:"200" pattern:"^[a-z0-9-]*$"`
	Status              *string                      `json:"status,omitempty" enum:"publish,draft,pending,private"`
	Type                *string                      `json:"type,omitempty" enum:"simple,variable" doc:"Set when creating. On an existing simple product, variable turns it into a product with variants (create them afterwards); any other change is refused."`
	Featured            *bool                        `json:"featured,omitempty"`
	CatalogVisibility   *string                      `json:"catalog_visibility,omitempty" enum:"visible,catalog,search,hidden"`
	Description         *string                      `json:"description,omitempty" maxLength:"100000"`
	ShortDescription    *string                      `json:"short_description,omitempty" maxLength:"20000"`
	SEOTitle            *string                      `json:"seo_title,omitempty" maxLength:"200"`
	SEODescription      *string                      `json:"seo_description,omitempty" maxLength:"500"`
	TemplateSuffix      *string                      `json:"template_suffix,omitempty" maxLength:"100" pattern:"^[a-z0-9_-]*$" doc:"Theme template suffix; empty uses the default product template"`
	SKU                 *string                      `json:"sku,omitempty" maxLength:"100"`
	RegularPrice        *string                      `json:"regular_price,omitempty" pattern:"^(\\d+(\\.\\d{1,6})?)?$"`
	SalePrice           *string                      `json:"sale_price,omitempty" pattern:"^(\\d+(\\.\\d{1,6})?)?$"`
	TaxStatus           *string                      `json:"tax_status,omitempty" enum:"taxable,shipping,none"`
	ManageStock         *bool                        `json:"manage_stock,omitempty"`
	StockQuantity       *int                         `json:"stock_quantity,omitempty" minimum:"-1000000" maximum:"1000000" doc:"Initial quantity when creating. An update carrying it fails with 422 stock_quantity_not_editable; adjust stock with POST /api/v1/products/{product_id}/inventory."`
	StockStatus         *string                      `json:"stock_status,omitempty" enum:"instock,outofstock,onbackorder"`
	Backorders          *string                      `json:"backorders,omitempty" enum:"no,notify,yes"`
	Virtual             *bool                        `json:"virtual,omitempty"`
	Weight              *string                      `json:"weight,omitempty" pattern:"^(\\d+(\\.\\d+)?)?$"`
	Dimensions          *Dimensions                  `json:"dimensions,omitempty"`
	BrandIDs            *[]int64                     `json:"brand_ids,omitempty" maxItems:"50"`
	Tags                *[]string                    `json:"tags,omitempty" maxItems:"50" doc:"Tag names; missing tags are created"`
	ImageIDs            *[]int64                     `json:"image_ids,omitempty" maxItems:"50" doc:"Media library ids; the first is the main image"`
	Options             *[]ProductOptionInput        `json:"options,omitempty" maxItems:"3"`
}

// VariationInput updates one variation; omitted fields are left as they are.
// It has no quantity: stock moves only through the inventory adjustment.
type VariationInput struct {
	SelectedOptions *[]SelectedOptionInput `json:"selected_options,omitempty" minItems:"1" maxItems:"3"`
	DeliveryPeriods *[]DeliveryPeriod      `json:"delivery_periods,omitempty" maxItems:"32"`
	UnitMeasurement *UnitMeasurement       `json:"unit_measurement,omitempty"`
	Virtual         *bool                  `json:"virtual,omitempty"`
	Weight          *string                `json:"weight,omitempty" pattern:"^(\\d+(\\.\\d+)?)?$" doc:"Empty inherits parent weight; zero is explicit"`
	Dimensions      *Dimensions            `json:"dimensions,omitempty" doc:"Empty fields inherit parent dimensions"`
	Backorders      *string                `json:"backorders,omitempty" enum:"no,notify,yes"`
	ID              int64                  `json:"id"`
	Status          *string                `json:"status,omitempty" enum:"publish,private"`
	SKU             *string                `json:"sku,omitempty" maxLength:"100"`
	RegularPrice    *string                `json:"regular_price,omitempty" pattern:"^(\\d+(\\.\\d{1,6})?)?$"`
	SalePrice       *string                `json:"sale_price,omitempty" pattern:"^(\\d+(\\.\\d{1,6})?)?$"`
	ManageStock     *bool                  `json:"manage_stock,omitempty"`
	StockStatus     *string                `json:"stock_status,omitempty" enum:"instock,outofstock,onbackorder"`
	ImageID         *int64                 `json:"image_id,omitempty" doc:"0 removes the image"`
}
