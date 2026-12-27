package commerceread

import (
	"encoding/json"
	"fmt"
	"html"
	"slices"
	"strconv"
	"strings"

	"tabcommerce.io/domain/commerce/catalogstock"
	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/domain/storefront/checkout/wording"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

func marshal(v any) ([]byte, error) { return json.Marshal(v) }

// image is a stored image reference: an object carrying its URL, or the id of
// an uploaded media file.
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
	Virtual      bool            `json:"virtual"`
	Digital      bool            `json:"digital"`
	Multiple     bool            `json:"multiple"`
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

// optionValues reads a variant's choices in the order of the product's
// options: a list of values, a list of name and value pairs, or an object.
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

// available reports whether an item can be bought and, when its stock runs
// low, how many are left.
func (s *snapshot) available(tracked bool, stock, held int64, backorders, status string, threshold int32) (bool, *int) {
	if !tracked || !s.shop.ManageStockEnabled {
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

// products loads visible products by id or slug and presents them in the
// selected market: its prices, translated texts and prefixed URLs. A product
// the market's catalogs leave out is not returned.
func (s *snapshot) products(ids []int64, slugs []string) ([]data.Product, error) {
	return s.loadProducts(ids, slugs, nil)
}

func (s *snapshot) loadProducts(ids []int64, slugs []string, source *routeSource) ([]data.Product, error) {
	if s.market.DisplayShop != s.shop.PricesIncludeTax && s.taxRules == nil {
		var err error
		s.taxRules, _, err = s.q.CatalogStock().TaxRules(s.ctx)
		if err != nil {
			return nil, err
		}
		if s.taxRules == nil {
			s.taxRules = []pricing.TaxRule{}
		}
	}
	if len(ids) == 0 && len(slugs) == 0 {
		return []data.Product{}, nil
	}
	if ids == nil {
		ids = []int64{}
	}
	if slugs == nil {
		slugs = []string{}
	}
	// Only the editor's direct product page can resolve a draft. Shared
	// links, cart reads, listings and recommendations remain published-only.
	preview, scoped := sites.CurrentPreview(s.ctx)
	rows, err := s.q.NativeProducts(s.ctx, sqlc.NativeProductsParams{Ids: ids, Slugs: slugs, EditorDetail: source != nil && scoped && preview.Kind == "editor"})
	if err != nil {
		return nil, err
	}
	found := make([]int64, len(rows))
	for i, r := range rows {
		found[i] = r.ID
	}
	texts, err := s.translations("product", found)
	if err != nil {
		return nil, err
	}
	collections := make([][]collectionRef, len(rows))
	var listed []int64
	for i, r := range rows {
		_ = json.Unmarshal(r.VisibleCollections, &collections[i])
		for _, c := range collections[i] {
			listed = append(listed, c.ID)
		}
	}
	names, err := s.translations("merqa_collection", listed)
	if err != nil {
		return nil, err
	}
	var images []*data.Image
	out := make([]data.Product, 0, len(rows))
	for i, r := range rows {
		p, visible, err := s.product(r, texts[r.ID], source)
		if err != nil {
			return nil, err
		}
		if !visible {
			continue
		}
		for _, c := range collections[i] {
			slug := pick(names[c.ID]["slug"], c.Slug)
			p.Collections = append(p.Collections, data.CollectionRef{ID: strconv.FormatInt(c.ID, 10), Handle: slug, Title: pick(names[c.ID]["title"], c.Title), URL: s.sel.Prefix + data.CollectionPath(slug)})
		}
		for j := range p.Images {
			images = append(images, &p.Images[j])
		}
		for j := range p.Variants {
			images = append(images, p.Variants[j].Image)
		}
		out = append(out, p)
	}
	// These images belong to this fresh snapshot. Scope them before deriving
	// swatches, JSON and Liquid data without modifying the stored references.
	for _, image := range images {
		if image != nil {
			image.Src = sites.MediaURL(s.ctx, image.Src)
		}
	}
	if err := s.discovery.Options(s.ctx, s.sel.Market.ID, s.locale(), out); err != nil {
		return nil, err
	}
	for _, p := range out {
		for _, opt := range p.Options {
			for id, swatch := range opt.Swatches {
				if swatch.Image != "" {
					swatch.Image = sites.MediaURL(s.ctx, swatch.Image)
					opt.Swatches[id] = swatch
				}
			}
		}
	}
	if err := s.translateImageAlts(images); err != nil {
		return nil, err
	}
	return out, s.translateVariantTitles(out)
}

// collectionRef is one storefront-visible collection of a product, in the
// store's language.
type collectionRef struct {
	ID          int64
	Slug, Title string
}

func (s *snapshot) product(r sqlc.NativeProductsRow, text map[string]string, source *routeSource) (data.Product, bool, error) {
	id := strconv.FormatInt(r.ID, 10)
	slug := pick(text["slug"], r.Slug)
	p := data.Product{
		ID: id, Slug: slug, URL: s.sel.Prefix + data.ProductPath(slug), Type: r.ProductKind, ProductType: r.ProductType,
		Title: pick(text["title"], r.Title), SKU: r.Sku, DescriptionHTML: pick(text["description"], r.Description),
		ShortDescriptionHTML: pick(text["short_description"], r.ShortDescription),
		Vendor:               pick(r.Vendor, r.Brand), TemplateSuffix: r.TemplateSuffix, Images: []data.Image{}, Options: []data.Option{}, Variants: []data.Variant{},
		Collections: []data.CollectionRef{}, Complementary: []data.Product{}, Related: []data.Product{}, CustomizationFields: []data.CustomizationField{},
	}
	if len(r.DigitalFiles) > 0 {
		summary, single := digitalSummary(r.DigitalFiles, s.locale())
		p.DownloadSummary = summary
		p.FileOnly = r.Virtual && summary != ""
		p.SingleDownload = p.FileOnly && single && r.ProductKind == "simple"
		p.DescriptionHTML = summary + p.DescriptionHTML
		if p.ShortDescriptionHTML != "" {
			p.ShortDescriptionHTML = summary + p.ShortDescriptionHTML
		}
	}
	p.SEOTitle, p.SEODescription = s.searchListing(text, p.Title, r.SeoTitle, r.SeoDescription)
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
	_ = json.Unmarshal(r.CustomizationFields, &p.CustomizationFields)
	var variants []variantRow
	_ = json.Unmarshal(r.Variants, &variants)
	if r.ProductKind != "variable" || len(variants) == 0 {
		// A simple product sells as its own single variant.
		variants = []variantRow{{RegularPrice: r.RegularPrice, SalePrice: r.SalePrice, SKU: r.Sku, StockStatus: r.StockStatus, Backorders: r.Backorders}}
		if r.ProductKind == "variable" {
			return p, false, nil // a variable product without a published variant cannot be bought
		}
	}
	if source != nil {
		source.slug = r.Slug
		for _, v := range variants {
			source.variants = append(source.variants, v.ID)
		}
	}
	for _, v := range variants {
		price, listed, err := s.market.StorefrontPrice(r.ID, v.ID, v.RegularPrice, v.SalePrice)
		if err != nil {
			return p, false, ErrUnavailable
		}
		if price.Visible && r.TaxStatus == "taxable" && s.market.DisplayShop != s.shop.PricesIncludeTax {
			err = catalogstock.DisplayPrice(&price, s.shop, s.market.Market, r.TaxClass, s.taxRules)
			if err != nil {
				return p, false, err
			}
		}
		// Only an authenticated editor detail can return a draft row. A
		// simple draft may not have a price yet. Keep catalog exclusions,
		// and let AppendVariant mark it unpriced and unavailable to buy.
		if r.Draft && v.ID == 0 && v.RegularPrice == "" && v.SalePrice == "" {
			listed = true
			if s.market.ID != "" {
				listed, err = s.market.ListsAny(s.market.ID, r.ID, []int64{0})
				if err != nil {
					return p, false, ErrUnavailable
				}
			}
		}
		if !listed {
			continue
		}
		tracked, stock, held, backorders := v.ManageStock, v.Stock, v.Held, v.Backorders
		if !tracked && r.ManageStock {
			tracked, stock, held, backorders = true, r.Stock, r.Held, r.Backorders
		}
		inStock, public := s.available(tracked, stock, held, backorders, v.StockStatus, r.LowStockThreshold)
		item := data.Variant{
			ID: id, Title: v.Title, SKU: pick(v.SKU, r.Sku), Price: price.Unit, CompareAtPrice: price.CompareAt, InStock: inStock, PublicStock: public,
			Options: optionValues(v.OptionValues, p.Options), Image: v.Image.public(), QuantityPrices: []data.QuantityPrice{}, PickupLocations: []data.PickupLocation{},
		}
		if v.ID != 0 {
			item.ID = strconv.FormatInt(v.ID, 10)
			item.FileOnly = v.Virtual && v.Digital
			item.SingleDownload = item.FileOnly && !v.Multiple
		} else {
			item.FileOnly, item.SingleDownload = p.FileOnly, p.SingleDownload
		}
		for _, tier := range price.Tiers {
			item.QuantityPrices = append(item.QuantityPrices, data.QuantityPrice{MinimumQuantity: int(tier.MinimumQuantity), Price: tier.Unit})
		}
		item.Unpriced = !price.Visible
		p.AppendVariant(item)
	}
	if r.ProductKind == "variable" {
		p.FileOnly = len(p.Variants) > 0 && !slices.ContainsFunc(p.Variants, func(v data.Variant) bool { return !v.FileOnly })
		p.SingleDownload = p.FileOnly && !slices.ContainsFunc(p.Variants, func(v data.Variant) bool { return !v.SingleDownload })
		// An option value that only variants a shopper cannot see have (private ones, or ones the market hides) is not offered.
		for i := range p.Options {
			p.Options[i].Values = slices.DeleteFunc(p.Options[i].Values, func(value string) bool {
				return !slices.ContainsFunc(p.Variants, func(v data.Variant) bool { return i < len(v.Options) && v.Options[i] == value })
			})
		}
	}
	return p, len(p.Variants) > 0, nil
}

func pick(a, b string) string {
	if a != "" {
		return a
	}
	return b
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

// translations reads the selected market language's texts of the given
// objects. The store's own language has none.
func (s *snapshot) translations(kind string, ids []int64) (map[int64]map[string]string, error) {
	out := map[int64]map[string]string{}
	if len(ids) == 0 || s.sel.Market.ID == "" && s.sel.Locale == "" {
		return out, nil
	}
	ids = slices.Clone(ids)
	rows, err := s.q.ProjectTranslationFields(s.ctx, sqlc.ProjectTranslationFieldsParams{ObjectType: kind, Column2: ids, MarketID: s.sel.Market.ID, Locale: s.sel.Locale})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if out[r.ObjectID] == nil {
			out[r.ObjectID] = map[string]string{}
		}
		out[r.ObjectID][r.Field] = r.Value
	}
	return out, nil
}

func digitalSummary(raw []byte, locale string) (string, bool) {
	var rows []struct {
		Variant, File      string
		Bytes, Days, Limit int
		Replace, Multiple  bool
	}
	if json.Unmarshal(raw, &rows) != nil || len(rows) == 0 {
		return "", false
	}
	single := true
	var b strings.Builder
	b.WriteString("<p><strong>" + html.EscapeString(wording.Default(locale, "order_received.downloads")) + "</strong></p><ul>")
	for _, r := range rows {
		single = single && !r.Multiple
		b.WriteString("<li>")
		if r.Variant != "" {
			key := "checkout.download_extra"
			if r.Replace {
				key = "checkout.download_replaces"
			}
			b.WriteString(html.EscapeString(r.Variant) + " · " + html.EscapeString(wording.Default(locale, key)) + " · ")
		}
		fmt.Fprintf(&b, "%s · %d KB", html.EscapeString(r.File), (r.Bytes+1023)/1024)
		if r.Limit > 0 {
			fmt.Fprintf(&b, " · ×%d", r.Limit)
		}
		if r.Days > 0 {
			b.WriteString(" · " + html.EscapeString(strings.ReplaceAll(wording.Default(locale, "checkout.download_days"), "{{ count }}", strconv.Itoa(r.Days))))
		}
		b.WriteString("</li>")
	}
	b.WriteString("</ul>")
	return b.String(), single
}
