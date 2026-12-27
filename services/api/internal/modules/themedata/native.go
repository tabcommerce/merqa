package themedata

import (
	"context"
	"encoding/json"

	"slices"
	"strconv"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"

	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/domain/storefront/discovery"
)

const (
	maxPageSize = 48
)

type view struct {
	catalog discovery.Catalog
	ctx     context.Context
	q       *sqlc.Queries
	store   uuid.UUID
	shop    sqlc.NativeShopFactsRow
	sel     storefront.Selection
}

var currencySymbols = map[string]string{
	"USD": "$", "EUR": "€", "GBP": "£", "JPY": "¥", "CNY": "¥", "AUD": "A$", "CAD": "C$", "CHF": "CHF", "HKD": "HK$", "SGD": "S$",
	"NZD": "NZ$", "SEK": "kr", "NOK": "kr", "DKK": "kr", "PLN": "zł", "CZK": "Kč", "INR": "₹", "KRW": "₩", "BRL": "R$", "MXN": "MX$",
	"TWD": "NT$", "THB": "฿", "VND": "₫", "ILS": "₪", "TRY": "₺", "ZAR": "R", "AED": "AED", "SAR": "SAR", "MYR": "RM", "PHP": "₱", "IDR": "Rp",
}

func (v *view) shopData() data.Shop {
	symbol := currencySymbols[v.catalog.Market.Money.Currency]
	if symbol == "" {
		symbol = v.catalog.Market.Money.Currency
	}
	shop := data.Shop{
		Market: v.sel.Market.ID, URLPrefix: v.sel.Prefix, Name: v.shop.Name, Locale: v.locale(),
		Currency: v.catalog.Market.Money.Currency, CurrencyDecimals: v.catalog.Market.Money.Decimals, CurrencySymbol: symbol,
	}
	storefront.LocalizeMoney(&shop)
	return shop
}

// locale is the language this request browses in: the selected market language, else the store's own.
func (v *view) locale() string {
	return pick(v.sel.Locale, v.shop.Locale)
}

func pick(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// image is a stored image reference: an object carrying its URL, or the id of an uploaded media file.
type image struct {
	ID     int64  `json:"id"`
	Src    string `json:"src"`
	URL    string `json:"url"`
	Alt    string `json:"alt"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

func (i *image) UnmarshalJSON(raw []byte) error {
	type plain image
	var id int64
	if json.Unmarshal(raw, &id) == nil {
		i.ID = id
		return nil
	}
	var p plain
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil // an unreadable image is no image
	}
	*i = image(p)
	if i.Src == "" {
		i.Src = i.URL
	}
	return nil
}

func (i image) public() *data.Image {
	if i.Src == "" {
		return nil
	}
	id := ""
	if i.ID > 0 {
		id = strconv.FormatInt(i.ID, 10)
	}
	return &data.Image{ID: id, Src: i.Src, Alt: i.Alt, Width: i.Width, Height: i.Height, Sizes: []data.ImageSize{}}
}

func decodeImage(raw []byte) image {
	var i image
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &i)
	}
	return i
}

type variantRow struct {
	ID           int64           `json:"id"`
	Title        string          `json:"title"`
	SKU          string          `json:"sku"`
	RegularPrice string          `json:"regular_price"`
	SalePrice    string          `json:"sale_price"`
	ManageStock  bool            `json:"manage_stock"`
	StockStatus  string          `json:"stock_status"`
	Backorders   string          `json:"backorders"`
	Image        image           `json:"image"`
	OptionValues json.RawMessage `json:"option_values"`
	Stock        int64           `json:"stock"`
	Held         int64           `json:"held"`
}

// optionValues reads a variant's choices in the order of the product's options: a list of values, a list of
// name and value pairs, or an object.
func optionValues(raw json.RawMessage, options []data.Option) []string {
	out := []string{}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return append(out, list...)
	}
	named := map[string]string{}
	var pairs []struct{ Name, Value string }
	if json.Unmarshal(raw, &pairs) == nil {
		for _, p := range pairs {
			named[p.Name] = p.Value
		}
	} else if json.Unmarshal(raw, &named) != nil {
		return out
	}
	for _, o := range options {
		out = append(out, named[o.Name])
	}
	return out
}

// available reports whether an item can be bought and, when its stock runs low, how many are left.
func available(storeTracks, tracked bool, stock, held int64, backorders, status string, threshold int32) (bool, *int) {
	if !tracked || !storeTracks {
		return status != "outofstock", nil
	}
	left := max(stock-held, 0)
	if backorders != "" && backorders != "no" {
		return true, nil
	}
	var public *int
	if threshold > 0 && left <= int64(threshold) {
		n := int(left)
		public = &n
	}
	return left > 0, public
}

// products loads visible products by id or slug. A product without a price, or a variable product without a
// published variant, cannot be bought and is not returned.
func (v *view) products(ids []int64, slugs []string) ([]data.Product, error) {
	if len(ids) == 0 && len(slugs) == 0 {
		return []data.Product{}, nil
	}
	if ids == nil {
		ids = []int64{}
	}
	if slugs == nil {
		slugs = []string{}
	}
	rows, err := v.q.ThemeDataProducts(v.ctx, sqlc.ThemeDataProductsParams{Ids: ids, Slugs: slugs})
	if err != nil {
		return nil, err
	}
	out := make([]data.Product, 0, len(rows))
	for _, r := range rows {
		p, visible, err := v.product(r)
		if err != nil {
			return nil, err
		}
		if visible {
			out = append(out, p)
		}
	}
	return out, v.catalog.Q.Options(v.ctx, v.sel.Market.ID, v.locale(), out)
}

func (v *view) product(r sqlc.ThemeDataProductsRow) (data.Product, bool, error) {
	id := strconv.FormatInt(r.ID, 10)
	p := data.Product{
		ID: id, Slug: r.Slug, URL: v.sel.Prefix + data.ProductPath(r.Slug), Type: r.ProductKind, ProductType: r.ProductType,
		Title: r.Title, SKU: r.Sku, DescriptionHTML: r.Description, ShortDescriptionHTML: r.ShortDescription,
		SEOTitle: pick(r.SeoTitle, r.Title), SEODescription: r.SeoDescription,
		Vendor: pick(r.Vendor, r.Brand), TemplateSuffix: r.TemplateSuffix, Images: []data.Image{}, Options: []data.Option{}, Variants: []data.Variant{},
		Collections: []data.CollectionRef{}, Complementary: []data.Product{}, Related: []data.Product{}, CustomizationFields: []data.CustomizationField{},
	}
	var images []image
	_ = json.Unmarshal(r.Images, &images)
	for _, i := range images {
		if public := i.public(); public != nil {
			p.Images = append(p.Images, *public)
		}
	}
	_ = json.Unmarshal(r.Options, &p.Options)
	for i := range p.Options {
		if p.Options[i].Values == nil {
			p.Options[i].Values = []string{}
		}
	}
	_ = json.Unmarshal(r.Tags, &p.Tags)
	var collections []struct {
		ID          int64
		Slug, Title string
	}
	_ = json.Unmarshal(r.Collections, &collections)
	for _, c := range collections {
		p.Collections = append(p.Collections, data.CollectionRef{ID: strconv.FormatInt(c.ID, 10), Handle: c.Slug, Title: c.Title, URL: v.sel.Prefix + data.CollectionPath(c.Slug)})
	}
	var variants []variantRow
	_ = json.Unmarshal(r.Variants, &variants)
	if r.ProductKind != "variable" {
		// A simple product sells as its own single variant.
		variants = []variantRow{{RegularPrice: r.RegularPrice, SalePrice: r.SalePrice, SKU: r.Sku, StockStatus: r.StockStatus, Backorders: r.Backorders}}
	}
	for _, row := range variants {
		offer, listed, err := v.catalog.Market.StorefrontPrice(r.ID, row.ID, row.RegularPrice, row.SalePrice)
		if err != nil {
			return p, false, err
		}
		if !listed {
			continue
		}
		price := offer.Unit
		tracked, stock, held, backorders := row.ManageStock, row.Stock, row.Held, row.Backorders
		if !tracked && r.ManageStock {
			tracked, stock, held, backorders = true, r.Stock, r.Held, r.Backorders
		}
		inStock, public := available(r.StockTracked, tracked, stock, held, backorders, row.StockStatus, r.LowStockThreshold)
		item := data.Variant{
			ID: id, Title: row.Title, SKU: pick(row.SKU, r.Sku), Price: price, InStock: inStock, PublicStock: public,
			Options: optionValues(row.OptionValues, p.Options), Image: row.Image.public(), QuantityPrices: []data.QuantityPrice{}, PickupLocations: []data.PickupLocation{},
		}
		item.CompareAtPrice = offer.CompareAt
		for _, tier := range offer.Tiers {
			item.QuantityPrices = append(item.QuantityPrices, data.QuantityPrice{MinimumQuantity: int(tier.MinimumQuantity), Price: tier.Unit})
		}
		if row.ID != 0 {
			item.ID = strconv.FormatInt(row.ID, 10)
		}
		item.Unpriced = !offer.Visible
		p.AppendVariant(item)
	}
	if r.ProductKind == "variable" {
		// An option value only unpublished variants have is not offered.
		for i := range p.Options {
			p.Options[i].Values = slices.DeleteFunc(p.Options[i].Values, func(value string) bool {
				return !slices.ContainsFunc(p.Variants, func(item data.Variant) bool { return i < len(item.Options) && item.Options[i] == value })
			})
		}
	}
	return p, len(p.Variants) > 0, nil
}

// ordered returns the loaded products in the order of ids, dropping the missing.
func ordered(items []data.Product, ids []int64) []data.Product {
	byID := make(map[string]data.Product, len(items))
	for _, p := range items {
		byID[p.ID] = p
	}
	out := make([]data.Product, 0, len(ids))
	for _, id := range ids {
		if p, ok := byID[strconv.FormatInt(id, 10)]; ok {
			out = append(out, p)
		}
	}
	return out
}

// listing is where a product query looks: the whole shop, a collection.
type listing struct {
	collection int64
}

func (v *view) query(where listing, in data.ProductQuery) (*data.ProductQueryResult, error) {
	in.Collection = where.collection
	out, ids, err := v.catalog.List(v.ctx, in)
	if err == discovery.ErrFilter || err == discovery.ErrCapacity {
		return nil, ErrInvalid
	}
	if err != nil {
		return nil, err
	}
	items, err := v.products(ids, nil)
	if err != nil {
		return nil, err
	}
	out.Products = ordered(items, ids)
	return out, nil
}
