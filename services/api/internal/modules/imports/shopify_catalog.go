package imports

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

const shopPriceFields = "sku price compareAtPrice taxable inventoryQuantity inventoryPolicy inventoryItem { tracked requiresShipping }"
const shopProductFields = `title handle descriptionHtml status onlineStoreUrl vendor productType tags seo { title description }
 hasOnlyDefaultVariant options { name optionValues { name } }
 variants(first:1) { nodes { ` + shopPriceFields + ` } }
 collections(first:100) { nodes { id } pageInfo { hasNextPage } }
 media(first:50) { nodes { ... on MediaImage { image { url } } } pageInfo { hasNextPage } }`

type shopItem map[string]any
type shopQuerySpec struct {
	root, fields string
	limit        int
	convert      func(json.RawMessage) (shopItem, error)
}

var shopQueries = map[string]shopQuerySpec{
	"terms":       {"collections", "title handle descriptionHtml", 50, shopCollection},
	"products":    {"products", shopProductFields, 3, shopProduct},
	"variations":  {"productVariants", "title product { id hasOnlyDefaultVariant } selectedOptions { name value } " + shopPriceFields, 50, shopVariant},
	"customers":   {"customers", shopCustomerFields, 50, shopCustomer},
	"orders":      {"orders", shopOrderFields, 2, shopOrder},
	"content":     {"pages", "title handle body isPublished", 20, shopContent},
	"blogs":       {"blogs", "title handle", 50, shopContent},
	"articles":    {"articles", "title handle body summary isPublished blog { id handle }", 20, shopContent},
	"menus":       {"menus", shopMenuFields, 10, nil},
	"redirection": {"urlRedirects", "path target", 50, shopRedirect},
}

type shopRef struct{ ID string }

func (r shopRef) id(kind string) int64 {
	n, ok := strings.CutPrefix(r.ID, "gid://shopify/"+kind+"/")
	if !ok {
		return 0
	}
	id, err := strconv.ParseInt(n, 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

func shopCollection(raw json.RawMessage) (shopItem, error) {
	var c struct {
		shopRef
		Title, Handle, DescriptionHTML string
	}
	if json.Unmarshal(raw, &c) != nil || c.Title == "" || c.Handle == "" {
		return nil, sourceFailure(SourceInvalid)
	}
	id := c.id("Collection")
	return shopItem{"id": id, "term_id": id, "parent": 0, "taxonomy": "product_cat", "name": c.Title, "slug": c.Handle, "path": "/collections/" + c.Handle, "description": c.DescriptionHTML}, nil
}

type shopPrice struct {
	SKU, Price, CompareAtPrice, InventoryPolicy string
	InventoryQuantity                           *int
	InventoryItem                               struct{ Tracked, RequiresShipping bool }
	Taxable                                     bool
}

func (p shopPrice) apply(item shopItem) error {
	price, ok := new(big.Rat).SetString(p.Price)
	if !ok || price.Sign() < 0 {
		return sourceFailure(SourceInvalid)
	}
	item["sku"], item["regular_price"] = p.SKU, p.Price
	if compare, ok := new(big.Rat).SetString(p.CompareAtPrice); ok && compare.Cmp(price) > 0 {
		item["regular_price"], item["sale_price"] = p.CompareAtPrice, p.Price
	}
	item["backorders"], item["stock_status"] = "no", "instock"
	if p.InventoryPolicy == "CONTINUE" {
		item["backorders"] = "yes"
	}
	if p.InventoryItem.Tracked {
		if p.InventoryQuantity == nil {
			return sourceFailure(SourceInvalid)
		}
		item["manage_stock"], item["stock"] = "yes", *p.InventoryQuantity
		if *p.InventoryQuantity <= 0 {
			item["stock_status"] = "outofstock"
		}
	}
	if !p.InventoryItem.RequiresShipping {
		item["virtual"] = "yes"
	}
	if !p.Taxable {
		item["tax_status"] = "none"
	}
	return nil
}

func shopProduct(raw json.RawMessage) (shopItem, error) {
	var p struct {
		shopRef
		Title, Handle, DescriptionHTML, Status, OnlineStoreURL, Vendor, ProductType string
		Tags                                                                        []string
		SEO                                                                         struct{ Title, Description string }
		HasOnlyDefaultVariant                                                       bool
		Variants                                                                    shopConnection[shopPrice]
		Collections                                                                 shopConnection[shopRef]
		Media                                                                       shopConnection[struct{ Image struct{ URL string } }]
		Options                                                                     []struct {
			Name         string
			OptionValues []struct{ Name string }
		}
	}
	if json.Unmarshal(raw, &p) != nil || p.Title == "" || p.Handle == "" || !p.Collections.complete() || !p.Media.complete() {
		return nil, sourceFailure(SourceInvalid)
	}
	var collections []int64
	for _, c := range p.Collections.Nodes {
		id := c.id("Collection")
		if id == 0 {
			return nil, sourceFailure(SourceInvalid)
		}
		collections = append(collections, id)
	}
	var images []string
	for _, n := range p.Media.Nodes {
		if n.Image.URL != "" {
			images = append(images, n.Image.URL)
		}
	}
	item := shopItem{"id": p.id("Product"), "title": p.Title, "slug": p.Handle, "description": p.DescriptionHTML, "vendor": p.Vendor, "product_type": p.ProductType, "tags": p.Tags, "images": images,
		"seo":   map[string]string{"title": p.SEO.Title, "description": p.SEO.Description},
		"terms": map[string][]int64{"product_cat": collections}, "post_status": "draft", "type": "variable", "stock_status": "instock", "backorders": "no"}
	if p.Status == "ACTIVE" && p.OnlineStoreURL != "" {
		item["post_status"], item["path"] = "publish", "/products/"+p.Handle
	}
	if p.HasOnlyDefaultVariant {
		if len(p.Variants.Nodes) != 1 {
			return nil, sourceFailure(SourceInvalid)
		}
		item["type"] = "simple"
		return item, p.Variants.Nodes[0].apply(item)
	}
	if len(p.Options) == 0 {
		return nil, sourceFailure(SourceInvalid)
	}
	attrs := map[string]shopItem{}
	for i, o := range p.Options {
		values := make([]string, 0, len(o.OptionValues))
		for _, v := range o.OptionValues {
			values = append(values, v.Name)
		}
		attrs[o.Name] = shopItem{"name": o.Name, "position": i, "values": values, "is_variation": 1, "is_taxonomy": 0}
	}
	item["attributes"] = attrs
	return item, nil
}

func shopVariant(raw json.RawMessage) (shopItem, error) {
	var v struct {
		shopRef
		shopPrice
		Product struct {
			shopRef
			HasOnlyDefaultVariant bool
		}
		Title           string
		SelectedOptions []struct{ Name, Value string }
	}
	if json.Unmarshal(raw, &v) != nil || v.Product.id("Product") == 0 {
		return nil, sourceFailure(SourceInvalid)
	}
	if v.Product.HasOnlyDefaultVariant {
		return nil, nil
	}
	options := map[string]string{}
	for _, o := range v.SelectedOptions {
		if o.Name == "" || o.Value == "" {
			return nil, sourceFailure(SourceInvalid)
		}
		options[o.Name] = o.Value
	}
	if len(options) == 0 {
		return nil, sourceFailure(SourceInvalid)
	}
	item := shopItem{"id": v.id("ProductVariant"), "parent_id": v.Product.id("Product"), "title": v.Title, "post_status": "publish", "options": options}
	return item, v.apply(item)
}

// Stage images before the page transaction. Replaying the same CDN object
// uses the media library's idempotency key. Never forward the Admin token.
func (s *Service) shopImages(ctx context.Context, store uuid.UUID, base string, page sourcePage) error {
	for i, raw := range page.Items {
		var p struct{ Images []string }
		if json.Unmarshal(raw, &p) != nil {
			return sourceFailure(SourceInvalid)
		}
		if len(p.Images) == 0 {
			continue
		}
		var ids []int64
		for _, src := range p.Images {
			u, err := url.Parse(src)
			if err != nil || u.Scheme != "https" || u.Host != "cdn.shopify.com" || u.User != nil || s.deps.ImportMedia == nil {
				return sourceFailure(SourceInvalid)
			}
			hash := sha256.Sum256([]byte(base + "\n" + src))
			id, err := s.deps.ImportMedia(ctx, store, src, hex.EncodeToString(hash[:]))
			if err != nil {
				return sourceFailure(SourceUnavailable)
			}
			ids = append(ids, id)
		}
		var item map[string]json.RawMessage
		if err := json.Unmarshal(raw, &item); err != nil {
			return err
		}
		item["image_ids"], _ = json.Marshal(ids)
		page.Items[i], _ = json.Marshal(item)
	}
	return nil
}
