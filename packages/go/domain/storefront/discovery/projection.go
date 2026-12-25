package discovery

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"tabcommerce.io/domain/storefront/customgraph"
	"tabcommerce.io/domain/storefront/data"
)

// NativeFields reads documents once for the graph. The graph resolves references
// before exposing positioned fields, so hidden targets cannot enter specifications.
func (q *Queries) NativeFields(ctx context.Context, market, locale string, products, variants []int64) ([]customgraph.NativeField, error) {
	rows, err := q.PublicCatalogMetafields(ctx, PublicCatalogMetafieldsParams{Products: products, Variants: variants})
	if err != nil {
		return nil, err
	}
	out := make([]customgraph.NativeField, len(rows))
	values := make([][]string, len(rows))
	var labels []label
	for i, r := range rows {
		out[i] = customgraph.NativeField{OwnerKind: r.OwnerType, OwnerID: r.OwnerID, Namespace: r.Namespace, Key: r.Key, Name: r.Name, Positioned: r.Positioned, Type: r.ValueType, List: r.IsList, Value: r.Value}
		if r.Positioned {
			labels = append(labels, label{"metafield_definition", r.ID, ""})
		}
		if r.ValueType != "single_line_text_field" {
			continue
		}
		if r.IsList {
			err = json.Unmarshal(r.Value, &values[i])
		} else {
			values[i] = make([]string, 1)
			err = json.Unmarshal(r.Value, &values[i][0])
		}
		if err != nil {
			return nil, err
		}
		for _, v := range values[i] {
			labels = append(labels, label{"metafield_value", r.ID, v})
		}
	}
	translations, err := q.translate(ctx, market, locale, labels)
	if err != nil {
		return nil, err
	}
	for i, vs := range values {
		if t := translations[label{"metafield_definition", rows[i].ID, ""}]; t != "" {
			out[i].Name = t
		}
		changed := false
		for j, v := range vs {
			if t := translations[label{"metafield_value", rows[i].ID, v}]; t != "" {
				vs[j] = t
				changed = true
			}
		}
		if !changed {
			continue
		}
		if rows[i].IsList {
			out[i].Value, err = json.Marshal(vs)
		} else {
			out[i].Value, err = json.Marshal(vs[0])
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Options matches source names before applying any translations. Only values
// already admitted by the market's published offers can reach the theme, which
// also gets the source names: they say what an option is in every language.
func (q *Queries) Options(ctx context.Context, market, locale string, products []data.Product) error {
	var ids []int64
	for _, p := range products {
		if len(p.Options) > 0 {
			id, e := strconv.ParseInt(p.ID, 10, 64)
			if e != nil {
				return e
			}
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.ProductOptions(ctx, ids)
	if err != nil {
		return err
	}
	type choice struct{ product, name, value string }
	lookup := map[choice]label{}
	swatches := map[int64]data.OptionSwatch{}
	var labels []label
	for _, r := range rows {
		id := strconv.FormatInt(r.ProductID, 10)
		k := choice{id, r.OptionName, ""}
		if _, ok := lookup[k]; !ok {
			lookup[k] = label{"product_option", r.OptionID, r.OptionName}
			labels = append(labels, lookup[k])
		}
		if r.SwatchHex != "" {
			swatches[r.ValueID] = data.OptionSwatch{Color: r.SwatchHex, Image: r.SwatchImage}
		}
		k.value = r.ValueName
		lookup[k] = label{"product_option_value", r.ValueID, r.ValueName}
		labels = append(labels, lookup[k])
	}
	texts, err := q.translate(ctx, market, locale, labels)
	if err != nil {
		return err
	}
	for i := range products {
		p := &products[i]
		for j, o := range p.Options {
			p.Options[j].SourceName, p.Options[j].SourceValues = o.Name, slices.Clone(o.Values)
			k := choice{p.ID, o.Name, ""}
			if t := texts[lookup[k]]; t != "" {
				p.Options[j].Name = t
			}
			for n, v := range o.Values {
				k.value = v
				l := lookup[k]
				valueID := strconv.FormatInt(l.id, 10)
				p.Options[j].ValueIDs = append(p.Options[j].ValueIDs, valueID)
				if swatch, ok := swatches[l.id]; ok {
					if p.Options[j].Swatches == nil {
						p.Options[j].Swatches = map[string]data.OptionSwatch{}
					}
					p.Options[j].Swatches[valueID] = swatch
				}
				if t := texts[l]; t != "" {
					o.Values[n] = t
				}
			}
			for n, v := range p.Variants {
				if len(v.Options) <= j {
					continue
				}
				k.value = v.Options[j]
				if t := texts[lookup[k]]; t != "" {
					v.Options[j] = t
					p.Variants[n].Title = "" // Rebuild from the translated choices before explicit variant title overrides.
				}
			}
		}
		for j, v := range p.Variants {
			if v.Title == "" {
				p.Variants[j].Title = strings.Join(v.Options, " / ")
			}
		}
	}
	return nil
}

// DisplayChoice is a variant's choice in the shopper's language, with the merchant's word for the value.
type DisplayChoice struct {
	SelectedChoicesRow
	SourceValue string
}

// DisplayChoices resolves the cart's selected variants in two batches. It
// never mutates the stock rows that checkout uses for its order snapshot.
func (q *Queries) DisplayChoices(ctx context.Context, market, locale string, ids []int64) (map[int64][]DisplayChoice, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.SelectedChoices(ctx, ids)
	if err != nil {
		return nil, err
	}
	keys := make([]label, 0, 2*len(rows))
	for _, r := range rows {
		keys = append(keys, label{"product_option", r.OptionID, ""}, label{"product_option_value", r.ValueID, ""})
	}
	texts, err := q.translate(ctx, market, locale, keys)
	if err != nil {
		return nil, err
	}
	out := map[int64][]DisplayChoice{}
	for _, row := range rows {
		r := DisplayChoice{row, row.ValueName}
		if t := texts[label{"product_option", r.OptionID, ""}]; t != "" {
			r.OptionName = t
		}
		if t := texts[label{"product_option_value", r.ValueID, ""}]; t != "" {
			r.ValueName = t
		}
		out[r.VariantID] = append(out[r.VariantID], r)
	}
	return out, nil
}
