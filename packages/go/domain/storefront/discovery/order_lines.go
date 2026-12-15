package discovery

import (
	"context"
	"strings"
)

// OrderLine is an order line whose words a page or a mail is about to show.
type OrderLine struct {
	ProductID, VariantID int64
	Title, VariantTitle  *string
}

// NameOrderLines writes the lines' product and variant names in a market's language. An order keeps the
// words it was placed with, and goods renamed since show those: their translation is of another name.
func (q *Queries) NameOrderLines(ctx context.Context, market, locale string, lines []OrderLine) error {
	var products, variants []int64
	for _, l := range lines {
		if l.ProductID != 0 {
			products = append(products, l.ProductID)
		}
		if l.VariantID != 0 {
			variants = append(variants, l.VariantID)
		}
	}
	if len(products) == 0 || locale == "" {
		return nil
	}
	rows, err := q.ProductNames(ctx, ProductNamesParams{MarketID: market, Locale: locale, Ids: products})
	if err != nil {
		return err
	}
	names := map[int64]ProductNamesRow{}
	for _, r := range rows {
		names[r.ID] = r
	}
	choices, err := q.DisplayChoices(ctx, market, locale, variants)
	if err != nil {
		return err
	}
	for _, l := range lines {
		if n := names[l.ProductID]; n.Shown != "" && n.Title == *l.Title {
			*l.Title = n.Shown
		}
		var shown, source []string
		for _, c := range choices[l.VariantID] {
			shown, source = append(shown, c.ValueName), append(source, c.SourceValue)
		}
		if len(source) > 0 && strings.Join(source, " / ") == *l.VariantTitle {
			*l.VariantTitle = strings.Join(shown, " / ")
		}
	}
	return nil
}
