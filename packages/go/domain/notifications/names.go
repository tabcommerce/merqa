package notifications

import (
	"context"

	"tabcommerce.io/domain/storefront/discovery"
)

// NameOrderItems writes the product and variant names of an order email's items in one language
// (discovery.NameOrderLines). Each item arrives with its product_id and variant_id, which no template
// reads: they are taken out again.
func NameOrderItems(ctx context.Context, db discovery.DBTX, market, locale string, vars map[string]any) error {
	type named struct {
		item           map[string]any
		title, variant string
	}
	var goods []*named
	var lines []discovery.OrderLine
	for _, k := range []string{"order", "shipment"} {
		owner, _ := vars[k].(map[string]any)
		items, _ := owner["items"].([]any)
		for _, v := range items {
			item, ok := v.(map[string]any)
			if !ok {
				continue
			}
			g := &named{item: item}
			g.title, _ = item["name"].(string)
			g.variant, _ = item["variant"].(string)
			product, _ := item["product_id"].(float64)
			variant, _ := item["variant_id"].(float64)
			delete(item, "product_id")
			delete(item, "variant_id")
			goods = append(goods, g)
			lines = append(lines, discovery.OrderLine{ProductID: int64(product), VariantID: int64(variant), Title: &g.title, VariantTitle: &g.variant})
		}
	}
	if err := discovery.New(db).NameOrderLines(ctx, market, locale, lines); err != nil {
		return err
	}
	for _, g := range goods {
		g.item["name"], g.item["variant"] = g.title, g.variant
	}
	return nil
}
