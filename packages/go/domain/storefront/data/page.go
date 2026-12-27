// Package data defines public, preloaded storefront data. It holds no credentials or network access.
package data

import (
	"encoding/json"
	"errors"

	themerefs "tabcommerce.io/themeproto/refs"
	themevalues "tabcommerce.io/themeproto/values"
)

// MaxFullProducts is how many refs per page may ask for a full product.
const MaxFullProducts = 12

type Ref struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	// Full requests the complete product (variants, options, media) instead
	// of a summary. Only product refs from single product settings set it.
	Full bool `json:"full,omitempty"`
}

type Route struct {
	Kind string `json:"kind"`
	Path string `json:"path,omitempty"`
	Page int    `json:"page,omitempty"`
}

type PageDataRequest struct {
	Checkout           bool                `json:"-"` // Only the trusted shell needs the store's message overrides.
	FontHandles        map[string][]string `json:"-"` // Per candidate template, from the same preparation as DataPlan.
	RequestPath        string              `json:"request_path,omitempty"`
	PreviewGrant       string              `json:"preview_grant,omitempty"`
	PreviewTheme       string              `json:"preview_theme,omitempty"`
	DataPlan           *themerefs.DataPlan `json:"data_plan,omitempty"`
	Query              *ProductQuery       `json:"query,omitempty"`
	Route              Route               `json:"route"`
	Refs               []Ref               `json:"refs"`
	CollectionProducts int                 `json:"collection_products"`
	PerPage            int                 `json:"per_page"`
}

// Context is the market and language a request runs in (bridge-api
// "Market context"). The zero value sends no header: the primary market in
// the site language.
type Context struct {
	Market string `json:"market,omitempty" maxLength:"32"`
	Locale string `json:"locale,omitempty" maxLength:"20"`
}

type Policy struct {
	// The checkout shell reads the localized document in process. Public theme data includes links only.
	ContentHTML string `json:"-"`
	Type        string `json:"type"`
	Title       string `json:"title"`
	URL         string `json:"url"`
}

type Shop struct {
	FreeShippingThreshold  *int64   `json:"free_shipping_threshold,omitempty" doc:"Minimum order value for free shipping in selected market minor units."`
	HomepageTitle          string   `json:"homepage_title,omitempty"`
	HomepageDescription    string   `json:"homepage_description,omitempty"`
	Policies               []Policy `json:"policies,omitempty"`
	RegistrationNoticeHTML string   `json:"registration_notice_html,omitempty" doc:"Short HTML fragment with strong, em, br and a href (HTTP, HTTPS, mailto, tel or relative path). Policy placeholders are resolved to published page links or plain labels."`
	CheckoutNoticeHTML     string   `json:"checkout_notice_html,omitempty" doc:"Short HTML fragment with strong, em, br and a href (HTTP, HTTPS, mailto, tel or relative path). Policy placeholders are resolved to published page links or plain labels."`
	// Market and URLPrefix are the market the request ran in and its URL
	// prefix ("" for the primary market's default language).
	Market            string `json:"market"`
	URLPrefix         string `json:"url_prefix"`
	Name              string `json:"name"`
	Description       string `json:"description"`
	Currency          string `json:"currency"`
	CurrencyDecimals  int    `json:"currency_decimals"`
	CurrencySymbol    string `json:"currency_symbol"`
	CurrencyPosition  string `json:"currency_position"`
	DecimalSeparator  string `json:"decimal_separator"`
	ThousandSeparator string `json:"thousand_separator"`
	Locale            string `json:"locale"`
	// Brand is the store brand (commerce-settings.md "Brand"); nil from a Bridge that predates it.
	Brand *Brand `json:"brand,omitempty"`
}

type BrandColors struct {
	Primary string `json:"primary"`
	Accent  string `json:"accent"`
}

type Brand struct {
	Logo             *Image            `json:"logo"`
	SquareLogo       *Image            `json:"square_logo"`
	CoverImage       *Image            `json:"cover_image"`
	Slogan           string            `json:"slogan"`
	ShortDescription string            `json:"short_description"`
	Colors           BrandColors       `json:"colors"`
	SocialLinks      map[string]string `json:"social_links"`
}

type ImageSize struct {
	Name   string `json:"name"`
	Src    string `json:"src"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type Image struct {
	ID     string      `json:"id"`
	Src    string      `json:"src"`
	Alt    string      `json:"alt"`
	Width  int         `json:"width"`
	Height int         `json:"height"`
	Sizes  []ImageSize `json:"sizes"`
}

type OptionSwatch struct {
	Color string `json:"color"`
	Image string `json:"image,omitempty"`
}

type Option struct {
	Swatches map[string]OptionSwatch `json:"swatches,omitempty"`

	ValueIDs []string `json:"value_ids,omitempty"`
	Name     string   `json:"name"`
	Values   []string `json:"values"`
	// SourceName and SourceValues (in the order of Values) are the merchant's own words for a
	// translated name; empty where nothing was translated.
	SourceName   string   `json:"source_name,omitempty"`
	SourceValues []string `json:"source_values,omitempty"`
}

// PickupLocation is one pickup location of a variant (shipping.md "Pickup in
// store"): ID is the location, Ready whether it holds the variant now, and
// PickUpTime Shopify's expected pickup date code ("twenty_four_hours").
type PickupLocation struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Address    string `json:"address"`
	PickUpTime string `json:"pick_up_time"`
	Ready      bool   `json:"ready"`
}

type QuantityPrice struct {
	UnitPrice       *UnitPrice `json:"unit_price,omitempty"`
	MinimumQuantity int        `json:"minimum_quantity"`
	Price           int64      `json:"price"`
}
type TaxShippingNotice struct {
	ShippingText string `json:"shipping_text,omitempty"`
	Tax          string `json:"tax"`
	Shipping     string `json:"shipping"`
	ShippingURL  string `json:"shipping_url,omitempty"`
}

func (n *TaxShippingNotice) Liquid() interface{} {
	if n == nil {
		return nil
	}
	return map[string]interface{}{"tax": n.Tax, "shipping": n.Shipping, "shipping_url": n.ShippingURL, "shipping_text": n.ShippingText}
}

type DeliveryTime struct {
	Text   string `json:"text,omitempty"`
	Varies bool   `json:"varies"`
}

func (d *DeliveryTime) Liquid() interface{} {
	if d == nil {
		return nil
	}
	return map[string]interface{}{"text": d.Text, "varies": d.Varies}
}

type UnitPrice struct {
	Amount    int64  `json:"amount"`
	Reference string `json:"reference"`
	Varies    bool   `json:"varies"`
}

func (u *UnitPrice) Liquid() interface{} {
	if u == nil {
		return nil
	}
	return map[string]interface{}{"amount": u.Amount, "reference": u.Reference, "varies": u.Varies}
}

type Variant struct {
	FileOnly            bool               `json:"-"`
	SingleDownload      bool               `json:"-"`
	Unpriced            bool               `json:"unpriced,omitempty"`
	ShippingUnavailable bool               `json:"shipping_unavailable,omitempty"`
	FeedIDs             map[string]string  `json:"feed_ids,omitempty"`
	DeliveryTime        *DeliveryTime      `json:"delivery_time,omitempty"`
	TaxShippingNotice   *TaxShippingNotice `json:"tax_shipping_notice,omitempty"`
	UnitPrice           *UnitPrice         `json:"unit_price,omitempty"`
	QuantityPrices      []QuantityPrice    `json:"quantity_prices"`
	PickupLocations     []PickupLocation   `json:"pickup_locations"`
	ID                  string             `json:"id"`
	Title               string             `json:"title"`
	SKU                 string             `json:"sku"`
	Price               int64              `json:"price"`
	LowestPriorPrice    *int64             `json:"lowest_prior_price,omitempty"`
	CompareAtPrice      *int64             `json:"compare_at_price"`
	InStock             bool               `json:"in_stock"`
	// PublicStock is the count the store's Woo stock display shows, nil when
	// hidden (storefront-shopping.md "Public stock").
	PublicStock *int     `json:"public_stock"`
	Options     []string `json:"options"`
	Image       *Image   `json:"image"`
	// Metafields are the variant's fields the merchant opened to the online store.
	Metafields Metafields `json:"-"`
}

// CollectionRef is a visible collection a product belongs to.
type CollectionRef struct {
	ID     string `json:"id"`
	Handle string `json:"handle"`
	Title  string `json:"title"`
	URL    string `json:"url"`
}

type CustomizationField struct {
	Key       string `json:"key"`
	Label     string `json:"label"`
	Type      string `json:"type"`
	Required  bool   `json:"required"`
	MaxLength int    `json:"max_length"`
}

type ProductReviewMedia struct {
	ID   int64  `json:"id"`
	MIME string `json:"mime_type"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	URL  string `json:"url"`
}

type ProductReviewReply struct {
	ID       int64  `json:"id"`
	Text     string `json:"text"`
	Reviewer string `json:"reviewer"`
}

type ProductReview struct {
	ID          int64                `json:"id"`
	ProductID   int64                `json:"product_id"`
	ProductName string               `json:"product_name"`
	Reviewer    string               `json:"reviewer"`
	Title       string               `json:"title,omitempty"`
	Text        string               `json:"text"`
	Rating      int                  `json:"rating"`
	Verified    bool                 `json:"verified"`
	CreatedAt   string               `json:"created_at"`
	Media       []ProductReviewMedia `json:"media"`
	Replies     []ProductReviewReply `json:"replies"`
}

type ProductReviews struct {
	Average      float64         `json:"average"`
	Count        int             `json:"count"`
	Total        int             `json:"total,omitempty"`
	Page         int             `json:"page,omitempty"`
	Pages        int             `json:"pages,omitempty"`
	RatingCounts map[string]int  `json:"rating_counts"`
	Allowed      bool            `json:"allowed"`
	Items        []ProductReview `json:"items,omitempty"`
}

type Specification struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	IsList bool   `json:"is_list"`
	Value  any    `json:"value"`
}

type Product struct {
	DownloadSummary      string               `json:"-"`
	FileOnly             bool                 `json:"-"`
	SingleDownload       bool                 `json:"-"`
	Unpriced             bool                 `json:"unpriced,omitempty"`
	Specifications       []Specification      `json:"specifications,omitempty"`
	ShippingUnavailable  bool                 `json:"shipping_unavailable,omitempty"`
	FeedIDs              map[string]string    `json:"feed_ids,omitempty"`
	DeliveryTime         *DeliveryTime        `json:"delivery_time,omitempty"`
	TaxShippingNotice    *TaxShippingNotice   `json:"tax_shipping_notice,omitempty"`
	UnitPrice            *UnitPrice           `json:"unit_price,omitempty"`
	ProductType          string               `json:"product_type"`
	CustomizationFields  []CustomizationField `json:"customization_fields"`
	Metafields           Metafields           `json:"-"`
	SEOTitle             string               `json:"seo_title"`
	SEODescription       string               `json:"seo_description"`
	ID                   string               `json:"id"`
	Slug                 string               `json:"slug"`
	URL                  string               `json:"url"`
	Title                string               `json:"title"`
	Type                 string               `json:"type"`
	SKU                  string               `json:"sku"`
	DescriptionHTML      string               `json:"description_html"`
	ShortDescriptionHTML string               `json:"short_description_html"`
	PriceMin             int64                `json:"price_min"`
	PriceMax             int64                `json:"price_max"`
	LowestPriorPrice     *int64               `json:"lowest_prior_price,omitempty"`
	CompareAtMin         *int64               `json:"compare_at_min"`
	InStock              bool                 `json:"in_stock"`
	OnSale               bool                 `json:"on_sale"`
	Images               []Image              `json:"images"`
	Options              []Option             `json:"options"`
	Variants             []Variant            `json:"variants"`
	Collections          []CollectionRef      `json:"collections"`
	Complementary        []Product            `json:"complementary"`
	Related              []Product            `json:"related"`
	Vendor               string               `json:"vendor"`
	Tags                 []string             `json:"tags,omitempty"`
	TemplateSuffix       string               `json:"template_suffix"`
	CombinedListing      *CombinedListing     `json:"combined_listing,omitempty"`
	Reviews              *ProductReviews      `json:"reviews,omitempty"`
}

// CombinedListing groups separate products sold as values of one option
// (Shopify combined listings), e.g. one product per colour.
type CombinedListing struct {
	Option string                 `json:"option"`
	Values []CombinedListingValue `json:"values"`
}

type CombinedListingValue struct {
	ProductID string `json:"product_id"`
	URL       string `json:"url"`
	Name      string `json:"name"`
	InStock   bool   `json:"in_stock"`
	Swatch    *Image `json:"swatch"`
}

// DefaultListingCacheTag is prefixed with the store ID by both Storefront and its purge publisher.
const DefaultListingCacheTag = "catalog:default-listing"

type Collection struct {
	FiltersAvailable         bool      `json:"filters_available"`
	FiltersUnavailableReason string    `json:"filters_unavailable_reason"`
	ResultsLimited           bool      `json:"results_limited"`
	ResultsLimit             int       `json:"results_limit"`
	TemplateSuffix           string    `json:"template_suffix"`
	Facets                   []Facet   `json:"facets"`
	ID                       string    `json:"id"`
	Slug                     string    `json:"slug"`
	URL                      string    `json:"url"`
	Title                    string    `json:"title"`
	DescriptionHTML          string    `json:"description_html"`
	SEOTitle                 string    `json:"seo_title"`
	SEODescription           string    `json:"seo_description"`
	Image                    *Image    `json:"image"`
	ProductCount             int       `json:"product_count"`
	Products                 []Product `json:"products"`
	Page                     int       `json:"page"`
	Pages                    int       `json:"pages"`
}

type Page struct {
	TemplateSuffix string `json:"template_suffix"`
	ID             string `json:"id"`
	Slug           string `json:"slug"`
	URL            string `json:"url"`
	Title          string `json:"title"`
	ContentHTML    string `json:"content_html"`
	SEOTitle       string `json:"seo_title"`
	SEODescription string `json:"seo_description"`
}

type Article struct {
	TemplateSuffix string `json:"template_suffix"`
	ID             string `json:"id"`
	Slug           string `json:"slug"`
	URL            string `json:"url"`
	Title          string `json:"title"`
	Excerpt        string `json:"excerpt"`
	ContentHTML    string `json:"content_html"`
	// PublishedAt is ISO 8601 with the site's offset.
	PublishedAt    string `json:"published_at"`
	Author         string `json:"author"`
	Image          *Image `json:"image"`
	SEOTitle       string `json:"seo_title"`
	SEODescription string `json:"seo_description"`
}

type Blog struct {
	TemplateSuffix string    `json:"template_suffix"`
	ID             string    `json:"id"`
	Slug           string    `json:"slug"`
	URL            string    `json:"url"`
	Title          string    `json:"title"`
	ArticleCount   int       `json:"article_count"`
	Articles       []Article `json:"articles"`
	Page           int       `json:"page"`
	Pages          int       `json:"pages"`
	SEOTitle       string    `json:"seo_title"`
	SEODescription string    `json:"seo_description"`
}

type MenuItem struct {
	Title string     `json:"title"`
	URL   string     `json:"url"`
	Items []MenuItem `json:"items"`
}

type Menu struct {
	Handle string     `json:"handle,omitempty"`
	ID     string     `json:"id"`
	Title  string     `json:"title"`
	Items  []MenuItem `json:"items"`
}

// Alternate is the page's resource in one market and language (hreflang).
type Alternate struct {
	Hreflang string `json:"hreflang"`
	Market   string `json:"market"`
	Locale   string `json:"locale"`
	URL      string `json:"url"`
}

type MetaobjectPage struct {
	ID             string `json:"id"`
	Type           string `json:"type"`
	Handle         string `json:"handle"`
	Title          string `json:"title"`
	URL            string `json:"url"`
	TemplateSuffix string `json:"template_suffix"`
	SEOTitle       string `json:"seo_title"`
	SEODescription string `json:"seo_description"`
}
type PageData struct {
	SourceLocale         string               `json:"-"`
	CheckoutWords        map[string]string    `json:"-"`
	SourceCheckoutWords  map[string]string    `json:"-"`
	FontHandles          map[string][]string  `json:"-"` // Per candidate template, from the same preparation as DataPlan.
	PriceSnapshotExpired bool                 `json:"price_snapshot_expired,omitempty"`
	PriceValidUntil      int64                `json:"price_valid_until,omitempty"` // Absolute deadline for the price and availability snapshot.
	Metaobject           *MetaobjectPage      `json:"metaobject"`
	CustomData           *themerefs.DataGraph `json:"custom_data,omitempty"`
	CustomBindings       themevalues.Bindings `json:"-"`
	Live                 bool                 `json:"-"` // Resolved per request (listing query, custom data): never cached.
	Shop                 Shop                 `json:"shop"`
	Alternates           []Alternate          `json:"alternates"`
	Route                struct {
		Redirect string `json:"redirect,omitempty"`
		Kind     string `json:"kind"`
		Found    bool   `json:"found"`
	} `json:"route"`
	Product    *Product    `json:"product"`
	Collection *Collection `json:"collection"`
	Page       *Page       `json:"page"`
	Article    *Article    `json:"article"`
	Blog       *Blog       `json:"blog"`
	Resources  struct {
		Products    []Product    `json:"products"`
		Collections []Collection `json:"collections"`
		Pages       []Page       `json:"pages"`
		Menus       []Menu       `json:"menus"`
		Images      []Image      `json:"images"`
		Blogs       []Blog       `json:"blogs"`
	} `json:"resources"`
}

// MarketPath is one market language and its URL prefix.
type MarketPath struct {
	Locale string `json:"locale"`
	Prefix string `json:"prefix"`
}

type Market struct {
	ConsentMode       string       `json:"effective_consent_mode,omitempty"`
	WithdrawalEnabled *bool        `json:"withdrawal_enabled,omitempty"`
	ParentID          string       `json:"parent_id,omitempty"`
	Domain            string       `json:"domain,omitempty"`
	ID                string       `json:"id"`
	Name              string       `json:"name"`
	Primary           bool         `json:"primary"`
	Countries         []string     `json:"countries"`
	Currency          string       `json:"currency"`
	Languages         []string     `json:"languages"`
	Paths             []MarketPath `json:"paths"`
}

// MarketDirectory lists a store's storefront markets for routing
// (market-inheritance.md "Directory"). The Bridge computes it from the
// runtime copy it applied and answers it to the apply; the platform stores
// it (store_runtime.directory) and the Storefront reads it from there.
type MarketDirectory struct {
	InactivePrefixes []string `json:"inactive_prefixes,omitempty"`
	// RetiredPrefixes are former storefront market language prefixes
	// (market-inheritance.md "Storefront markets and destinations").
	RetiredPrefixes []RetiredPrefix `json:"retired_prefixes,omitempty"`
	Markets         []Market        `json:"markets"`
}

// MaxMarketDirectoryBytes bounds a directory the platform stores: a store
// has at most 50 markets, and the largest real directory is a few KiB.
const MaxMarketDirectoryBytes = 64 << 10

// StoredMarketDirectory is the directory a Bridge answered, re-encoded in the
// platform's shape for storing (fields this version does not know are
// dropped). An answer without one (a Bridge older than the stored directory),
// or that is not a directory, is an error: the delivery is then not recorded.
func StoredMarketDirectory(raw json.RawMessage) ([]byte, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, errors.New("the Bridge answered no market directory")
	}
	if len(raw) > MaxMarketDirectoryBytes {
		return nil, errors.New("the market directory is too large")
	}
	var dir MarketDirectory
	if err := json.Unmarshal(raw, &dir); err != nil || dir.Markets == nil {
		return nil, errors.New("the Bridge answered a malformed market directory")
	}
	return json.Marshal(dir)
}

// RetiredPrefix is the prefix of a market language that is no longer a
// storefront and the storefront prefix ("" for the default) it redirects to.
type RetiredPrefix struct {
	Prefix string `json:"prefix"`
	Target string `json:"target"`
}

// Metafields are an owner's custom fields as Liquid reads them (namespace → key → {type, is_list,
// value}), projected from PageData.CustomData by storefront.ApplyCustomData. They never travel in
// JSON: the graph does, and every renderer projects it the same way.
type Metafields map[string]any

// AppendVariant keeps unpriced options selectable but outside all price
// ranges. A quoted price of zero is a valid offer.
func (p *Product) AppendVariant(v Variant) {
	first := len(p.Variants) == 0 || p.Unpriced
	if v.Unpriced {
		v.InStock, v.PublicStock = false, nil
		p.Unpriced = first
	} else {
		p.Unpriced = false
		if first || v.Price < p.PriceMin {
			p.PriceMin = v.Price
		}
		if first || v.Price > p.PriceMax {
			p.PriceMax = v.Price
		}
		if v.CompareAtPrice != nil {
			p.OnSale = true
			if p.CompareAtMin == nil || *v.CompareAtPrice < *p.CompareAtMin {
				p.CompareAtMin = v.CompareAtPrice
			}
		}
		p.InStock = p.InStock || v.InStock
	}
	p.Variants = append(p.Variants, v)
}
