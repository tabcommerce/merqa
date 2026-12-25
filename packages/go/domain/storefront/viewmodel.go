package storefront

import (
	"cmp"
	"net/url"
	"regexp"
	"sort"
	"strings"

	bridge "tabcommerce.io/domain/storefront/data"
	themerefs "tabcommerce.io/themeproto/refs"
	themevalues "tabcommerce.io/themeproto/values"
)

// The Liquid objects themes see (engine README, theme contract v1). Field
// names follow familiar storefront conventions; money is minor units.

func ShopDrop(shop bridge.Shop, origin string) map[string]interface{} {
	locale, _, _ := strings.Cut(shop.Locale, "_")
	if locale == "" {
		locale = "en"
	}
	policies := make([]interface{}, 0, len(shop.Policies))
	for _, p := range shop.Policies {
		policies = append(policies, map[string]interface{}{"type": p.Type, "title": p.Title, "url": p.URL})
	}
	var threshold interface{}
	if shop.FreeShippingThreshold != nil {
		threshold = *shop.FreeShippingThreshold
	}
	return map[string]interface{}{
		"free_shipping_threshold":  threshold,
		"policies":                 policies,
		"registration_notice_html": string(shop.RegistrationPrivacyNotice()), "checkout_notice_html": string(shop.CheckoutPrivacyNotice()),
		"name":              shop.Name,
		"description":       shop.Description,
		"url":               origin,
		"currency":          shop.Currency,
		"currency_decimals": shop.CurrencyDecimals,
		"money_format":      MoneyFormat(shop),
		"locale":            locale,
		"brand":             BrandDrop(shop),
	}
}

// BrandDrop is shop.brand (commerce-settings.md "Brand"). It is always an object, so a theme's
// `shop.brand.logo | default: …` works against a Bridge that predates Brand; the slogan is then
// the WordPress tagline the shop already carries.
func BrandDrop(shop bridge.Shop) map[string]interface{} {
	b := shop.Brand
	if b == nil {
		b = &bridge.Brand{Slogan: shop.Description}
	}
	image := func(img *bridge.Image) interface{} {
		if drop := ImageDrop(img); drop != nil {
			return drop
		}
		return nil
	}
	// Checked on read as well as on save (the Bridge stores whatever an admin-level writer puts in
	// merqa_brand): colours go into CSS and links into href, so anything else reads as blank.
	social := make(map[string]interface{}, len(b.SocialLinks))
	for network, link := range b.SocialLinks {
		if brandLink(link) {
			social[network] = link
		}
	}
	color := func(v string) string {
		if brandColor.MatchString(v) {
			return v
		}
		return ""
	}
	return map[string]interface{}{
		"logo": image(b.Logo), "square_logo": image(b.SquareLogo), "cover_image": image(b.CoverImage),
		"slogan": b.Slogan, "short_description": b.ShortDescription,
		"colors":       map[string]interface{}{"primary": color(b.Colors.Primary), "accent": color(b.Colors.Accent)},
		"social_links": social,
	}
}

// brandColor is a Brand colour as commerce-settings.md "Brand" stores it.
var brandColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// brandLink is an https URL with a host and nothing that could leave an attribute.
func brandLink(link string) bool {
	u, err := url.Parse(link)
	return err == nil && u.Scheme == "https" && u.Host != "" && len(link) <= 500 && !strings.ContainsAny(link, " \t\n\"'<>\\")
}

// RoutesDrop supplies market-aware storefront links to Liquid.
func RoutesDrop(prefix, shop string) map[string]interface{} {
	return map[string]interface{}{
		"root_url":              prefix + "/",
		"all_products_url":      prefix + "/" + ShopPath,
		"search_url":            prefix + "/search",
		"cart_url":              prefix + "/cart",
		"checkout_url":          prefix + "/checkout",
		"account_url":           prefix + "/account",
		"account_login_url":     prefix + "/account/login",
		"account_register_url":  prefix + "/account/register",
		"account_recover_url":   prefix + "/account/login#recover",
		"account_logout_url":    prefix + "/account/logout",
		"account_addresses_url": prefix + "/account/addresses",
		"account_profile_url":   prefix + "/account/profile",
		"account_wishlist_url":  prefix + "/account/wishlist",
		"reviews_url":           "/reviews/",
	}
}

func ImageDrop(img *bridge.Image) themevalues.Image {
	if img == nil || img.Src == "" {
		return nil
	}
	variants := make([]interface{}, 0, len(img.Sizes))
	for _, size := range img.Sizes {
		variants = append(variants, map[string]interface{}{"src": size.Src, "width": size.Width, "height": size.Height})
	}
	out := themevalues.Image{
		"id": img.ID, "src": img.Src, "alt": img.Alt, "width": img.Width, "height": img.Height,
		"variants": variants,
	}
	if img.Height > 0 {
		out["aspect_ratio"] = float64(img.Width) / float64(img.Height)
	}
	return out
}

// publicStock is the shown count, or an untyped nil Liquid treats as blank.
func publicStock(v *int) interface{} {
	if v == nil {
		return nil
	}
	return *v
}

func OptionalMoney(v *int64) interface{} {
	if v == nil {
		return nil
	}
	return *v
}

// Image media describes presentation only; source URLs keep the merchant's origin.
func imageMedia(img *bridge.Image, position int) map[string]interface{} {
	return map[string]interface{}{
		"id": img.ID, "media_type": "image", "position": position,
		"preview_image": ImageDrop(img), "src": img.Src, "alt": img.Alt,
		"width": img.Width, "height": img.Height,
	}
}

// ProductReviewsDrop shapes product.reviews for Liquid themes (product-reviews.md).
// Always returns a complete object with normalized 1-5 rating_counts and safe empty defaults.
func ProductReviewsDrop(productID string, r *bridge.ProductReviews) map[string]interface{} {
	writeURL := "/reviews/"
	if productID != "" {
		writeURL = "/reviews/?product=" + url.QueryEscape(productID)
	}
	counts := map[string]interface{}{"1": 0, "2": 0, "3": 0, "4": 0, "5": 0}
	out := map[string]interface{}{
		"average":       0.0,
		"count":         0,
		"total":         0,
		"page":          1,
		"pages":         0,
		"rating_counts": counts,
		"allowed":       false,
		"items":         []interface{}{},
		"write_url":     writeURL,
	}
	if r == nil {
		return out
	}
	for _, key := range []string{"1", "2", "3", "4", "5"} {
		if n := r.RatingCounts[key]; n > 0 {
			counts[key] = n
		}
	}
	total := r.Total
	if total == 0 && r.Count > 0 {
		total = r.Count
	}
	page := r.Page
	if page < 1 {
		page = 1
	}
	items := make([]interface{}, 0, len(r.Items))
	for _, item := range r.Items {
		media := make([]interface{}, 0, len(item.Media))
		for _, m := range item.Media {
			media = append(media, map[string]interface{}{
				"id": m.ID, "mime_type": m.MIME, "name": m.Name, "size": m.Size, "url": m.URL,
			})
		}
		replies := make([]interface{}, 0, len(item.Replies))
		for _, rep := range item.Replies {
			replies = append(replies, map[string]interface{}{
				"id": rep.ID, "reviewer": rep.Reviewer, "text": rep.Text,
			})
		}
		items = append(items, map[string]interface{}{
			"id":           item.ID,
			"product_id":   item.ProductID,
			"product_name": item.ProductName,
			"reviewer":     item.Reviewer,
			"title":        item.Title,
			"text":         item.Text,
			"rating":       item.Rating,
			"verified":     item.Verified,
			"created_at":   item.CreatedAt,
			"media":        media,
			"replies":      replies,
		})
	}
	out["average"] = r.Average
	out["count"] = r.Count
	out["total"] = total
	out["page"] = page
	out["pages"] = r.Pages
	out["allowed"] = r.Allowed
	out["items"] = items
	return out
}

// ProductDrop shapes a product. selectedVariant ("" = first available)
// only matters on the product page.
func ProductDrop(p bridge.Product, selectedVariant string) map[string]interface{} {
	images := make([]interface{}, 0, len(p.Images))
	gallery := append([]bridge.Image(nil), p.Images...)
	imageKey := func(img bridge.Image) string {
		if img.ID != "" {
			return "id:" + img.ID
		}
		return "src:" + img.Src
	}
	seenImages := map[string]bool{}
	for i := range p.Images {
		images = append(images, ImageDrop(&p.Images[i]))
		seenImages[imageKey(p.Images[i])] = true
	}
	for _, variant := range p.Variants {
		if variant.Image != nil && !seenImages[imageKey(*variant.Image)] {
			gallery = append(gallery, *variant.Image)
			seenImages[imageKey(*variant.Image)] = true
		}
	}
	media := make([]interface{}, 0, len(gallery))
	for i := range gallery {
		media = append(media, imageMedia(&gallery[i], i+1))
	}
	var featured interface{}
	if len(images) > 0 {
		featured = images[0]
	}
	customization := make([]interface{}, 0, len(p.CustomizationFields))
	for _, field := range p.CustomizationFields {
		customization = append(customization, map[string]interface{}{"key": field.Key, "label": field.Label, "type": field.Type, "required": field.Required, "max_length": field.MaxLength})
	}
	out := map[string]interface{}{
		"id":                   p.ID,
		"handle":               p.Slug,
		"url":                  p.URL,
		"title":                p.Title,
		"type":                 p.ProductType,
		"sku":                  p.SKU,
		"description":          p.DescriptionHTML,
		"short_description":    p.ShortDescriptionHTML,
		"download_summary":     p.DownloadSummary,
		"file_only":            p.FileOnly,
		"single_download":      p.SingleDownload,
		"price":                p.PriceMin,
		"price_min":            p.PriceMin,
		"price_max":            p.PriceMax,
		"price_varies":         p.PriceMin != p.PriceMax,
		"compare_at_price":     OptionalMoney(p.CompareAtMin),
		"compare_at_price_min": OptionalMoney(p.CompareAtMin),
		"tax_shipping_notice":  p.TaxShippingNotice.Liquid(),
		"delivery_time":        p.DeliveryTime.Liquid(),
		"unit_price":           p.UnitPrice.Liquid(),
		"lowest_prior_price":   OptionalMoney(p.LowestPriorPrice),
		"on_sale":              p.OnSale,
		"available":            p.InStock,
		"shipping_unavailable": p.ShippingUnavailable,
		"customization_fields": customization,
		"featured_image":       featured,
		"images":               images,
		"media":                media,
		"vendor":               p.Vendor,
		"tags":                 stringList(p.Tags),
		"template_suffix":      p.TemplateSuffix,
		"reviews":              ProductReviewsDrop(p.ID, p.Reviews),
	}
	if p.Unpriced {
		out["price"], out["price_min"], out["price_max"] = nil, nil, nil
	}
	specs := make([]any, 0, len(p.Specifications))
	for _, s := range p.Specifications {
		specs = append(specs, map[string]any{"key": s.Key, "name": s.Name, "type": s.Type, "is_list": s.IsList, "value": s.Value})
	}
	out["specifications"] = specs
	if len(p.Metafields) > 0 {
		out["metafields"] = metafieldsDrop(p.Metafields)
	}
	if len(media) > 0 {
		out["featured_media"] = media[0]
	}
	if p.Variants == nil {
		// A list summary has no variants; Shopify themes still read availability and
		// price from selected_or_first_available_variant (e.g. sold-out badges on cards).
		out["selected_or_first_available_variant"] = map[string]interface{}{
			"available": p.InStock, "shipping_unavailable": p.ShippingUnavailable, "price": out["price"],
			"tax_shipping_notice": p.TaxShippingNotice.Liquid(),
			"delivery_time":       p.DeliveryTime.Liquid(),
			"unit_price":          p.UnitPrice.Liquid(),
			"lowest_prior_price":  OptionalMoney(p.LowestPriorPrice),
			"compare_at_price":    OptionalMoney(p.CompareAtMin),
			"title":               "", "options": []interface{}{},
		}
		// A card shows the member's own value (Shopify lists each member as its own
		// product); the product page offers every sibling.
		if option := combinedOption(p, 1, true); option != nil {
			out["options_with_values"] = []interface{}{option}
			out["options_by_name"] = map[string]interface{}{strings.ToLower(p.CombinedListing.Option): option}
			out["options"] = []interface{}{p.CombinedListing.Option}
		}
		return out
	}

	variants := make([]interface{}, 0, len(p.Variants))
	var selected, firstAvailable map[string]interface{}
	for i := range p.Variants {
		v := p.Variants[i]
		pickup := make([]interface{}, 0, len(v.PickupLocations))
		for _, place := range v.PickupLocations {
			// Shopify's store_availability names: available and pick_up_time.
			pickup = append(pickup, map[string]interface{}{"id": place.ID, "name": place.Name, "address": place.Address, "available": place.Ready, "pick_up_time": place.PickUpTime})
		}
		tiers := make([]interface{}, 0, len(v.QuantityPrices))
		for _, tier := range v.QuantityPrices {
			tiers = append(tiers, map[string]interface{}{"minimum_quantity": tier.MinimumQuantity, "price": tier.Price,
				"unit_price": tier.UnitPrice.Liquid()})
		}
		drop := map[string]interface{}{
			"id": v.ID, "title": v.Title, "sku": v.SKU, "price": v.Price,
			"tax_shipping_notice": v.TaxShippingNotice.Liquid(),
			"delivery_time":       v.DeliveryTime.Liquid(),
			"unit_price":          v.UnitPrice.Liquid(),
			"lowest_prior_price":  OptionalMoney(v.LowestPriorPrice),
			"compare_at_price":    OptionalMoney(v.CompareAtPrice), "available": v.InStock,
			"shipping_unavailable": v.ShippingUnavailable,
			"inventory_quantity":   publicStock(v.PublicStock),
			"file_only":            v.FileOnly,
			"single_download":      v.SingleDownload,
			"options":              StringsToInterfaces(v.Options),
			"pickup_locations":     pickup,
			"quantity_prices":      tiers,
		}
		if v.Unpriced {
			drop["price"] = nil
		}
		if len(v.Metafields) > 0 {
			drop["metafields"] = metafieldsDrop(v.Metafields)
		}
		if v.Image != nil {
			drop["image"] = ImageDrop(v.Image)
			position := 1
			for index, img := range gallery {
				if imageKey(img) == imageKey(*v.Image) {
					position = index + 1
					break
				}
			}
			drop["featured_media"] = imageMedia(v.Image, position)
		}
		variants = append(variants, drop)
		if v.ID == selectedVariant {
			selected = drop
		}
		if firstAvailable == nil && v.InStock {
			firstAvailable = drop
		}
	}
	if selected == nil {
		selected = firstAvailable
	}
	if selected == nil && len(variants) > 0 {
		selected = variants[0].(map[string]interface{})
	}
	options := make([]interface{}, 0, len(p.Options))
	names := make([]interface{}, 0, len(p.Options))
	byName := map[string]interface{}{}
	for i, opt := range p.Options {
		value := ""
		if selected != nil {
			if vals, ok := selected["options"].([]interface{}); ok && i < len(vals) {
				value, _ = vals[i].(string)
			}
		}
		if value == "" && len(opt.Values) > 0 {
			value = opt.Values[0]
		}
		// Shopify option value drops: print as the name; availability, selection and a
		// swatch image taken from the first variant with that value.
		values := make([]interface{}, 0, len(opt.Values))
		for j, name := range opt.Values {
			drop := themevalues.OptionValue{"name": name, "source_name": name, "selected": name == value, "available": false}
			if j < len(opt.SourceValues) {
				drop["source_name"] = opt.SourceValues[j]
			}
			if j < len(opt.ValueIDs) {
				drop["id"] = opt.ValueIDs[j]
				if swatch, ok := opt.Swatches[opt.ValueIDs[j]]; ok {
					face := map[string]interface{}{"color": swatch.Color}
					if swatch.Image != "" {
						face["image"] = ImageDrop(&bridge.Image{Src: swatch.Image})
					}
					drop["swatch"] = face
				}
			}
			for _, v := range p.Variants {
				if i >= len(v.Options) || v.Options[i] != name {
					continue
				}
				if v.InStock {
					drop["available"] = true
				}
				if _, has := drop["swatch"]; !has && v.Image != nil {
					if img := ImageDrop(v.Image); img != nil {
						drop["swatch"] = map[string]interface{}{"image": img}
					}
				}
			}
			values = append(values, drop)
		}
		option := map[string]interface{}{
			"name": opt.Name, "source_name": cmp.Or(opt.SourceName, opt.Name), "position": i + 1, "values": values, "selected_value": value,
		}
		options = append(options, option)
		names = append(names, opt.Name)
		byName[strings.ToLower(opt.Name)] = option
	}
	if p.CombinedListing != nil {
		// Sibling products replace the matching option's single value (or add the option).
		position := len(options) + 1
		for i, name := range names {
			if strings.EqualFold(name.(string), p.CombinedListing.Option) {
				position = i + 1
			}
		}
		if option := combinedOption(p, position, false); option != nil {
			switch {
			case position > len(options):
				options = append(options, option)
				names = append(names, p.CombinedListing.Option)
				byName[strings.ToLower(p.CombinedListing.Option)] = option
			case len(p.Options[position-1].Values) > 1:
				// The product offers several values itself (its own variants stay
				// choosable); other members are added after them as links.
				own := options[position-1].(map[string]interface{})
				values := own["values"].([]interface{})
				taken := map[string]bool{}
				for _, v := range values {
					taken[strings.ToLower(v.(themevalues.OptionValue)["name"].(string))] = true
				}
				for _, v := range option["values"].([]interface{}) {
					drop := v.(themevalues.OptionValue)
					if drop["selected"] == true || taken[strings.ToLower(drop["name"].(string))] {
						continue
					}
					values = append(values, drop)
				}
				own["values"] = values
			default:
				options[position-1] = option
				byName[strings.ToLower(p.CombinedListing.Option)] = option
			}
		}
	}
	collections := make([]interface{}, 0, len(p.Collections))
	for _, c := range p.Collections {
		collections = append(collections, map[string]interface{}{"id": c.ID, "handle": c.Handle, "title": c.Title, "url": c.URL})
	}
	related := make([]interface{}, 0, len(p.Related))
	for _, r := range p.Related {
		related = append(related, ProductDrop(r, ""))
	}
	complementary := make([]interface{}, 0, len(p.Complementary))
	for _, r := range p.Complementary {
		complementary = append(complementary, ProductDrop(r, ""))
	}
	out["variants"] = variants
	out["selected_or_first_available_variant"] = selected
	out["options_with_values"] = options
	out["options_by_name"] = byName
	out["options"] = names
	out["has_only_default_variant"] = len(p.Options) == 0
	out["collections"] = collections
	out["related"] = related
	out["complementary"] = complementary
	return out
}

// metafieldsDrop is a drop's own copy of an owner's projected fields (ApplyCustomData), so a
// template selection merged into one drop never changes another drop of the same product.
func metafieldsDrop(fields bridge.Metafields) map[string]interface{} {
	return themerefs.MergeMetafields(nil, fields)
}

// combinedOption is a Shopify option whose values are sibling products: each value
// links to its product (product_url) and is selected on the product itself.
func combinedOption(p bridge.Product, position int, ownOnly bool) map[string]interface{} {
	if p.CombinedListing == nil || len(p.CombinedListing.Values) == 0 {
		return nil
	}
	values := make([]interface{}, 0, len(p.CombinedListing.Values))
	selected := ""
	for _, v := range p.CombinedListing.Values {
		if ownOnly && v.ProductID != p.ID {
			continue
		}
		drop := themevalues.OptionValue{"name": v.Name, "source_name": v.Name, "selected": v.ProductID == p.ID, "available": v.InStock, "product_url": v.URL}
		if v.ProductID == p.ID {
			selected = v.Name
		}
		if img := ImageDrop(v.Swatch); img != nil {
			drop["swatch"] = map[string]interface{}{"image": img}
		}
		values = append(values, drop)
	}
	if len(values) == 0 {
		return nil
	}
	return map[string]interface{}{"name": p.CombinedListing.Option, "source_name": p.CombinedListing.Option, "position": position, "values": values, "selected_value": selected}
}

func CollectionDrop(c bridge.Collection) map[string]interface{} {
	products := make([]interface{}, 0, len(c.Products))
	for _, p := range c.Products {
		products = append(products, ProductDrop(p, ""))
	}
	return map[string]interface{}{
		"id": c.ID, "handle": c.Slug, "url": c.URL, "title": c.Title, "description": c.DescriptionHTML,
		"filters_available": c.FiltersAvailable, "filters_unavailable_reason": c.FiltersUnavailableReason, "results_limited": c.ResultsLimited, "results_limit": c.ResultsLimit,
		"image": ImageDrop(c.Image), "products": products, "products_count": c.ProductCount, "pagination": PaginationDrop(c.URL, c.Page, c.Pages),
	}
}

func PaginationDrop(base string, current, pages int) map[string]interface{} {
	if pages < 1 {
		pages = 1
	}
	if current < 1 {
		current = 1
	}
	pagination := map[string]interface{}{"current_page": current, "pages": pages}
	if current > 1 {
		pagination["previous_url"] = PageURL(base, current-1)
	}
	if current < pages {
		pagination["next_url"] = PageURL(base, current+1)
	}
	return pagination
}

func PageDrop(p bridge.Page) map[string]interface{} {
	return map[string]interface{}{"id": p.ID, "handle": p.Slug, "url": p.URL, "title": p.Title, "content": p.ContentHTML}
}

func ArticleDrop(a bridge.Article) map[string]interface{} {
	out := map[string]interface{}{
		"id": a.ID, "handle": a.Slug, "url": a.URL, "title": a.Title, "excerpt": a.Excerpt,
		"published_at": a.PublishedAt, "author": a.Author, "image": ImageDrop(a.Image),
	}
	if a.ContentHTML != "" {
		out["content"] = a.ContentHTML
	}
	return out
}

func BlogDrop(b bridge.Blog) map[string]interface{} {
	articles := make([]interface{}, 0, len(b.Articles))
	for _, a := range b.Articles {
		articles = append(articles, ArticleDrop(a))
	}
	return map[string]interface{}{
		"id": b.ID, "handle": b.Slug, "url": b.URL, "title": b.Title, "articles": articles,
		"articles_count": b.ArticleCount, "pagination": PaginationDrop(b.URL, b.Page, b.Pages),
	}
}

func MenuDrop(m bridge.Menu, currentPath string) map[string]interface{} {
	var links func(items []bridge.MenuItem) []interface{}
	links = func(items []bridge.MenuItem) []interface{} {
		out := make([]interface{}, 0, len(items))
		for _, item := range items {
			out = append(out, map[string]interface{}{
				"title": item.Title, "url": item.URL, "active": item.URL == currentPath, "links": links(item.Items),
			})
		}
		return out
	}
	return map[string]interface{}{"id": m.ID, "title": m.Title, "links": links(m.Items)}
}

func StringsToInterfaces(values []string) []interface{} {
	out := make([]interface{}, 0, len(values))
	for _, v := range values {
		out = append(out, v)
	}
	return out
}

// searchListing sets the head's page_title and page_description
// (storefront-seo.md "Page titles and descriptions"). The Bridge sends the
// effective search values; a Bridge that predates them leaves the title and
// the given fallback description.
func searchListing(out themevalues.Bindings, title, seoTitle, description, seoDescription string) {
	out["page_title"] = title
	if seoTitle != "" {
		out["page_title"] = seoTitle
	}
	if seoDescription == "" {
		seoDescription = descriptionSnippet(description)
	}
	out["page_description"] = seoDescription
}

// Bindings turns page data into the render globals, and returns the cache
// tags of every resource on the page (architecture §2.1).
func Bindings(data *bridge.PageData, route Route, template, origin, requestPath string, queries ...url.Values) (themevalues.Bindings, []string) {
	tags := map[string]bool{}
	tagProduct := func(p bridge.Product) {
		tags["product:"+p.ID] = true
	}
	resources := map[string]interface{}{}
	for _, p := range data.Resources.Products {
		resources[themerefs.ResourceKey(themerefs.KindProduct, p.ID)] = ProductDrop(p, "")
		tagProduct(p)
	}
	for _, c := range data.Resources.Collections {
		resources[themerefs.ResourceKey(themerefs.KindCollection, c.ID)] = CollectionDrop(c)
		tags["collection:"+c.ID] = true
		for _, p := range c.Products {
			tagProduct(p)
		}
	}
	for _, p := range data.Resources.Pages {
		resources[themerefs.ResourceKey(themerefs.KindPage, p.ID)] = PageDrop(p)
		tags["page:"+p.ID] = true
	}
	linklists := map[string]interface{}{}
	for _, m := range data.Resources.Menus {
		menu := MenuDrop(m, requestPath)
		resources[themerefs.ResourceKey(themerefs.KindMenu, m.ID)] = menu
		if m.Handle != "" {
			linklists[m.Handle] = menu
		}
		tags["menu:"+m.ID] = true
	}
	for i := range data.Resources.Images {
		resources[themerefs.ResourceKey(themerefs.KindImage, data.Resources.Images[i].ID)] = ImageDrop(&data.Resources.Images[i])
	}
	for _, b := range data.Resources.Blogs {
		resources[themerefs.ResourceKey(themerefs.KindBlog, b.ID)] = BlogDrop(b)
		tags["blog:"+b.ID] = true
		for _, a := range b.Articles {
			tags["article:"+a.ID] = true
		}
	}

	out := themevalues.Bindings{
		"linklists":                linklists,
		"shop":                     ShopDrop(data.Shop, origin),
		"routes":                   RoutesDrop(data.Shop.URLPrefix, ShopPath),
		"request":                  map[string]interface{}{"host": strings.TrimPrefix(strings.TrimPrefix(origin, "https://"), "http://"), "path": requestPath, "page_type": strings.SplitN(template, ".", 2)[0]},
		"canonical_url":            PageURL(origin+requestPath, route.Page),
		themerefs.ResourcesBinding: resources,
	}
	switch {
	case data.Metaobject != nil:
		m := data.Metaobject
		out["metaobject"] = map[string]interface{}{"system": map[string]interface{}{"id": m.ID, "type": m.Type, "handle": m.Handle, "url": m.URL}, "title": m.Title}
		searchListing(out, m.Title, m.SEOTitle, "", m.SEODescription)
		tags["metaobject:"+m.ID] = true
	case data.Product != nil:
		out["product"] = ProductDrop(*data.Product, route.Variant)
		searchListing(out, data.Product.Title, data.Product.SEOTitle, data.Product.DescriptionHTML, data.Product.SEODescription)
		tagProduct(*data.Product)
		for _, r := range data.Product.Related {
			tagProduct(r)
		}
		for _, r := range data.Product.Complementary {
			tagProduct(r)
		}
	case data.Collection != nil:
		query := url.Values{}
		if len(queries) > 0 {
			query = queries[0]
		}
		c := *data.Collection
		if route.Kind == "search" {
			// The search page lists the shop's products; its links stay on /search.
			c.URL = data.Shop.URLPrefix + "/search"
		}
		out["collection"] = FilteredCollection(c, query)
		searchListing(out, c.Title, c.SEOTitle, c.DescriptionHTML, c.SEODescription)
		if route.Kind == "search" {
			collection := out["collection"].(map[string]interface{})
			terms := strings.TrimSpace(query.Get("q"))
			out["search"] = map[string]interface{}{"terms": terms, "performed": terms != "", "results": collection["products"], "results_count": collection["products_count"], "url": c.URL}
			for _, key := range []string{"filters", "filters_clear_url", "has_active_filters", "filters_available", "filters_unavailable_reason", "results_limited", "results_limit", "pagination", "sort_options", "sort_by", "default_sort_by"} {
				out["search"].(map[string]interface{})[key] = collection[key]
			}
			out["page_title"] = "Search"
			delete(out, "page_description")
		}
		tags["collection:"+data.Collection.ID] = true
		for _, p := range data.Collection.Products {
			tagProduct(p)
		}
	case data.Page != nil:
		out["page"] = PageDrop(*data.Page)
		searchListing(out, data.Page.Title, data.Page.SEOTitle, data.Page.ContentHTML, data.Page.SEODescription)
		tags["page:"+data.Page.ID] = true
	case data.Article != nil: // before its blog, which comes along
		out["article"] = ArticleDrop(*data.Article)
		summary := data.Article.Excerpt
		if strings.TrimSpace(summary) == "" {
			summary = data.Article.ContentHTML
		}
		searchListing(out, data.Article.Title, data.Article.SEOTitle, summary, data.Article.SEODescription)
		tags["article:"+data.Article.ID] = true
	case data.Blog != nil:
		out["blog"] = BlogDrop(*data.Blog)
		searchListing(out, data.Blog.Title, data.Blog.SEOTitle, "", data.Blog.SEODescription)
		tags["blog:"+data.Blog.ID] = true
		for _, a := range data.Blog.Articles {
			tags["article:"+a.ID] = true
		}
	}
	if route.Kind == "index" {
		out["page_description"] = data.Shop.Description
		if data.Shop.HomepageTitle != "" {
			out["page_title"] = data.Shop.HomepageTitle
		}
		if data.Shop.HomepageDescription != "" {
			out["page_description"] = data.Shop.HomepageDescription
		}
	}
	if template == "404" {
		delete(out, "canonical_url")
	} else if image := pageImage(data, origin); image != nil {
		out["page_image"] = image
	}
	list := make([]string, 0, len(tags))
	for tag := range tags {
		list = append(list, tag)
	}
	for kind, raw := range data.CustomBindings {
		projected, _ := raw.(map[string]interface{})
		if kind == themerefs.ResourcesBinding {
			for key, value := range projected {
				if existing, ok := resources[key].(map[string]interface{}); ok {
					if fields, ok := value.(map[string]interface{}); ok {
						mergeSelected(existing, fields["metafields"])
					}
				} else {
					resources[key] = value
				}
			}
		} else if kind == "metaobject" {
			if existing, ok := out[kind].(map[string]interface{}); ok {
				for key, value := range projected {
					existing[key] = value
				}
			}
		} else if existing, ok := out[kind].(map[string]interface{}); ok {
			mergeSelected(existing, projected["metafields"])
		}
	}
	attachListedMetafields(out, resources)
	sort.Strings(list)
	return out, list
}

// mergeSelected adds the fields a template selected to a drop's own open fields. Both come from the
// same graph; a selected field wins because it may carry deeper reference hops.
func mergeSelected(drop map[string]interface{}, selected interface{}) {
	fields, _ := selected.(map[string]interface{})
	if len(fields) == 0 {
		return
	}
	own, _ := drop["metafields"].(map[string]interface{})
	drop["metafields"] = themerefs.MergeMetafields(themerefs.MergeMetafields(nil, own), fields)
}

// attachListedMetafields gives listed product summaries the custom data selected
// for them (template root product:listed), which arrives keyed by product resource.
func attachListedMetafields(out themevalues.Bindings, resources map[string]interface{}) {
	attach := func(list interface{}) {
		items, _ := list.([]interface{})
		for _, item := range items {
			drop, ok := item.(map[string]interface{})
			if !ok {
				continue
			}
			id, _ := drop["id"].(string)
			resource, ok := resources[themerefs.ResourceKey(themerefs.KindProduct, id)].(map[string]interface{})
			if !ok || resource["metafields"] == nil {
				continue
			}
			mergeSelected(drop, resource["metafields"])
		}
	}
	if c, ok := out["collection"].(map[string]interface{}); ok {
		attach(c["products"])
	}
	if p, ok := out["product"].(map[string]interface{}); ok {
		attach(p["related"])
		attach(p["complementary"])
	}
	for key, value := range resources {
		if strings.HasPrefix(key, themerefs.KindCollection+":") {
			if c, ok := value.(map[string]interface{}); ok {
				attach(c["products"])
			}
		}
	}
}

// stringList is a Liquid array of strings; nil becomes empty so `contains` and
// `size` work on every product.
func stringList(values []string) []interface{} {
	out := make([]interface{}, 0, len(values))
	for _, v := range values {
		out = append(out, v)
	}
	return out
}
