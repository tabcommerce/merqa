package imports

import (
	"context"
	"encoding/json"
	"html"
	"net/url"
	"path"
	"strconv"
	"strings"
)

type wooRow map[string]any
type wooID struct{ ID int64 }
type wooProduct struct {
	Password                      string `json:"post_password"`
	ID                            int64
	Type, Name, Slug, Status, SKU string
	Description, Permalink        string
	Weight, Backorders            string
	Short                         string     `json:"short_description"`
	Regular                       string     `json:"regular_price"`
	Sale                          string     `json:"sale_price"`
	Managed                       sourceText `json:"manage_stock"`
	Stock                         *int64     `json:"stock_quantity"`
	StockStatus                   string     `json:"stock_status"`
	Tax                           string     `json:"tax_status"`
	Virtual                       bool
	Dimensions                    struct{ Length, Width, Height string }
	Categories, Tags, Brands      []wooID
	Images                        []struct{ Src string }
	Attributes                    []struct {
		ID                 int64
		Name, Option       string
		Options            []string
		Visible, Variation bool
		Position           int
	}
}

func (m sourceReader) wooProductRow(p wooProduct, parent int64) wooRow {
	yes := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	row := wooRow{
		"id": p.ID, "type": p.Type, "title": p.Name,
		"slug": p.Slug, "post_status": p.Status, "sku": p.SKU,
		"description": p.Description, "short_description": p.Short, "regular_price": p.Regular,
		"sale_price": p.Sale, "weight": p.Weight, "width": p.Dimensions.Width,
		"height": p.Dimensions.Height, "length": p.Dimensions.Length, "stock": p.Stock,
		"manage_stock": yes(p.Managed == "true" || p.Managed == "yes"), "stock_status": p.StockStatus, "tax_status": p.Tax,
		"backorders": p.Backorders, "virtual": yes(p.Virtual),
	}
	attrs, options := wooRow{}, map[string]string{}
	for _, a := range p.Attributes {
		k := strings.ToLower(strings.TrimSpace(a.Name))
		if a.ID > 0 {
			k = "attribute-" + strconv.FormatInt(a.ID, 10)
		}
		if parent != 0 {
			options[k] = a.Option
			continue
		}
		attrs[k] = wooRow{"name": a.Name, "position": a.Position, "values": a.Options, "is_visible": boolNumber(a.Visible), "is_variation": boolNumber(a.Variation), "is_taxonomy": 0}
	}
	if parent != 0 {
		row["type"], row["parent_id"], row["options"], row["allow_any"] = "variation", parent, options, true
		return row
	}
	if p.Type != "variable" && p.Type != "simple" {
		row["skip"] = "unsupported_product"
	}
	if p.Status == "publish" {
		row["path"] = m.publicPath(p.Permalink)
	}
	row["attributes"] = attrs
	terms := map[string][]int64{}
	for key, refs := range map[string][]wooID{"product_cat": p.Categories, "product_tag": p.Tags, "product_brand": p.Brands} {
		for _, ref := range refs {
			terms[key] = append(terms[key], ref.ID)
		}
	}
	row["terms"] = terms
	var images []string
	for _, pic := range p.Images {
		if pic.Src != "" {
			images = append(images, pic.Src)
		}
	}
	row["images"] = images
	return row
}

func boolNumber(v bool) int {
	if v {
		return 1
	}
	return 0
}

func wooTime(v string) string { return strings.Replace(v, "T", " ", 1) }

func (m sourceReader) wooItem(ctx context.Context, resource string, part int, parent int64, raw json.RawMessage) (wooRow, error) {
	id, _ := sourceID(raw)
	bad := sourceFailure(SourceInvalid)
	switch resource {
	case "products", "variations":
		var p wooProduct
		if json.Unmarshal(raw, &p) != nil || p.Status == "" || parent == 0 && p.Name == "" {
			return nil, bad
		}
		if p.Password != "" {
			return wooRow{"id": id, "skip": "protected_content"}, nil
		}
		return m.wooProductRow(p, parent), nil
	case "terms":
		var t struct {
			Name, Slug, Description, Permalink string
			Parent                             int64
		}
		if json.Unmarshal(raw, &t) != nil || t.Name == "" {
			return nil, bad
		}
		return wooRow{
			"id": id, "term_id": id, "taxonomy": []string{"product_cat", "product_tag", "product_brand"}[part],
			"name": t.Name, "slug": t.Slug, "description": t.Description,
			"parent": t.Parent, "path": m.publicPath(t.Permalink),
		}, nil
	case "orders":
		return m.wooOrder(ctx, raw)
	case "customers":
		var c struct {
			Email             string
			First             string `json:"first_name"`
			Last              string `json:"last_name"`
			Created           string `json:"date_created_gmt"`
			Billing, Shipping json.RawMessage
		}
		if json.Unmarshal(raw, &c) != nil {
			return nil, bad
		}
		row := wooRow{"id": id, "email": c.Email, "registered_at": wooTime(c.Created), "first_name": c.First, "last_name": c.Last, "billing": c.Billing, "shipping": c.Shipping}
		if c.Email == "" {
			row["skip"] = "missing_email"
		}
		return row, nil
	case "reviews":
		var v struct {
			Review, Status string
			Product        int64  `json:"product_id"`
			Created        string `json:"date_created_gmt"`
			Verified       bool
			Rating         int
		}
		if json.Unmarshal(raw, &v) != nil {
			return nil, bad
		}
		row := wooRow{
			"id": id, "product_id": v.Product, "created_at": wooTime(v.Created),
			"rating": v.Rating, "body": v.Review, "moderation_state": boolNumber(v.Status == "approved"),
			"verified": v.Verified,
		}
		if v.Status != "approved" && v.Status != "hold" && v.Status != "unapproved" {
			row["skip"] = "unsupported_review"
		}
		return row, nil
	case "content", "media":
		var p struct {
			Link, Slug, Status      string
			Title, Content, Excerpt struct {
				Rendered  string
				Protected bool
			}
			Source string `json:"source_url"`
			Mime   string `json:"mime_type"`
		}
		if json.Unmarshal(raw, &p) != nil {
			return nil, bad
		}
		if resource == "media" {
			u, e := url.Parse(p.Source)
			if e != nil {
				return nil, bad
			}
			return wooRow{"id": id, "filename": path.Base(u.Path), "mime_type": p.Mime}, nil
		}
		if p.Content.Protected || p.Excerpt.Protected || p.Status != "publish" {
			return wooRow{"id": id, "skip": "protected_content"}, nil
		}
		return wooRow{
			"id": id, "type": []string{"page", "post"}[part], "title": html.UnescapeString(p.Title.Rendered),
			"content": p.Content.Rendered, "excerpt": p.Excerpt.Rendered, "slug": p.Slug,
			"path": m.publicPath(p.Link),
		}, nil
	}
	return nil, bad
}

// Decode amounts as exact JSON decimals. Do not copy order keys, payments,
// extensions or customer metadata into import receipts.
func (m sourceReader) wooOrder(ctx context.Context, raw json.RawMessage) (wooRow, error) {
	var o struct {
		ID                              int64
		Number, Status, Currency, Total string
		Customer                        int64  `json:"customer_id"`
		Created                         string `json:"date_created_gmt"`
		Completed                       string `json:"date_completed_gmt"`
		Billing, Shipping               json.RawMessage
		Lines                           []map[string]json.RawMessage `json:"line_items"`
		ShippingLines                   []map[string]json.RawMessage `json:"shipping_lines"`
		Fees                            []map[string]json.RawMessage `json:"fee_lines"`
		Coupons                         []map[string]json.RawMessage `json:"coupon_lines"`
		Taxes                           []map[string]json.RawMessage `json:"tax_lines"`
		Refunds                         []wooID
	}
	if json.Unmarshal(raw, &o) != nil || o.Total == "" || o.Currency == "" || o.Created == "" {
		return nil, sourceFailure(SourceInvalid)
	}
	var items []wooRow
	add := func(kind, name string, lines []map[string]json.RawMessage) {
		for _, l := range lines {
			items = append(items, wooRow{
				"type": kind, "name": l[name], "product_id": l["product_id"],
				"variation_id": l["variation_id"], "qty": l["quantity"], "line_subtotal": l["subtotal"],
				"line_subtotal_tax": l["subtotal_tax"], "line_total": l["total"], "cost": l["total"],
				"line_tax": l["total_tax"], "total_tax": l["total_tax"], "discount_amount": l["discount"],
				"discount_amount_tax": l["discount_tax"], "tax_amount": l["tax_total"], "shipping_tax_amount": l["shipping_tax_total"],
			})
		}
	}
	add("line_item", "name", o.Lines)
	add("shipping", "method_title", o.ShippingLines)
	add("coupon", "code", o.Coupons)
	add("fee", "name", o.Fees)
	add("tax", "label", o.Taxes)
	var refunds []wooRow
	for _, ref := range o.Refunds {
		if ref.ID <= 0 {
			return nil, sourceFailure(SourceInvalid)
		}
		data, _, err := m.getWoo(ctx, m.base+"/wp-json/wc/v3/orders/"+strconv.FormatInt(o.ID, 10)+"/refunds/"+strconv.FormatInt(ref.ID, 10), true, sourcePageBytes)
		if err != nil {
			return nil, err
		}
		var r struct {
			ID      int64
			Amount  string
			Created string `json:"date_created_gmt"`
		}
		if json.Unmarshal(data, &r) != nil || r.ID != ref.ID || r.Amount == "" || r.Created == "" {
			return nil, sourceFailure(SourceInvalid)
		}
		refunds = append(refunds, wooRow{"amount": r.Amount, "created_at": wooTime(r.Created)})
	}
	return wooRow{
		"id": o.ID, "number": o.Number, "status": "wc-" + o.Status,
		"currency": o.Currency, "total": o.Total, "customer_id": o.Customer,
		"created_at": wooTime(o.Created), "completed_at": wooTime(o.Completed), "billing": o.Billing,
		"shipping": o.Shipping, "items": items, "refunds": refunds,
	}, nil
}
