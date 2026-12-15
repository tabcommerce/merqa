package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"tabcommerce.io/domain/storefront/data"
)

var ErrFilter = errors.New("merqa_bad_filter")
var ErrCapacity = errors.New("merqa_filters_unavailable")
var decimal = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

type label struct {
	kind string
	id   int64
	raw  string
}
type value struct {
	data.FacetValue
	source      label
	selected    bool
	number      *big.Rat
	lastProduct int64
}
type field struct {
	data.Facet
	custom            bool
	bit               uint32
	source            label
	values            map[string]*value
	selected          map[string]bool
	low, high         *big.Rat
	smallest, largest *value
}
type filters struct {
	ordered  []*field
	keys     map[string]*field
	defs     map[int64]*field
	options  []string
	ids      []int64
	required uint32
}

func (q *Queries) configure(ctx context.Context, raw []byte, locale, sourceLocale string, conditions []data.ProductFilter) (*filters, error) {
	var config []struct {
		Key, Label string
		Labels     map[string]string
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return nil, err
	}
	if len(config) > 25 || len(conditions) > 10 {
		return nil, ErrFilter
	}
	var keys []string
	for _, c := range config {
		keys = append(keys, c.Key)
	}
	sources, err := q.Sources(ctx, keys)
	if err != nil {
		return nil, err
	}
	known := map[string]SourcesRow{}
	for _, s := range sources {
		known[s.SourceKey] = s
	}
	fs := &filters{keys: map[string]*field{}, defs: map[int64]*field{}}
	for i, c := range config {
		f := &field{Facet: data.Facet{Key: c.Key, Type: "list", Values: []data.FacetValue{}}, bit: 1 << i, values: map[string]*value{}, selected: map[string]bool{}}
		switch c.Key {
		case "price", "availability", "tag", "brand":
			f.Label = data.FilterLabel(locale, strings.ToUpper(c.Key[:1])+c.Key[1:])
			if c.Key == "price" {
				f.Type = "price"
			}
		default:
			s, ok := known[c.Key]
			if !ok {
				continue
			}
			f.Label = s.Name
			if s.ValueType == "option" {
				fs.options = append(fs.options, strings.TrimPrefix(c.Key, "option:"))
			} else {
				fs.defs[s.ID] = f
				fs.ids = append(fs.ids, s.ID)
				f.source = label{"metafield_definition", s.ID, ""}
				switch s.ValueType {
				case "number_integer", "number_decimal":
					f.Type = "number"
				case "boolean":
					f.Type = "boolean"
				}
			}
		}
		if custom := c.Labels[locale]; custom != "" {
			f.Label = custom
			f.custom = true
		} else if c.Label != "" && (locale == sourceLocale || locale == "") {
			f.Label = c.Label
			f.custom = true
		}
		fs.keys[c.Key] = f
		fs.ordered = append(fs.ordered, f)
	}
	total := 0
	for _, c := range conditions {
		f := fs.keys[c.Key]
		if f == nil || fs.required&f.bit != 0 || utf8.RuneCountInString(c.Key) > 160 {
			return nil, ErrFilter
		}
		fs.required |= f.bit
		if f.Type == "price" || f.Type == "number" {
			if len(c.Values) > 0 || c.Min == "" && c.Max == "" {
				return nil, ErrFilter
			}
			for i, b := range []string{c.Min, c.Max} {
				if b == "" {
					continue
				}
				if len(b) > 40 || !decimal.MatchString(b) {
					return nil, ErrFilter
				}
				n, _ := new(big.Rat).SetString(b)
				if f.Type == "price" && n.Sign() < 0 {
					return nil, ErrFilter
				}
				if i == 0 {
					f.low = n
				} else {
					f.high = n
				}
			}
			if f.low != nil && f.high != nil && f.low.Cmp(f.high) > 0 {
				return nil, ErrFilter
			}
		} else {
			if (f.Type == "boolean" || c.Key == "availability") && len(c.Values) == 1 {
				c.Values = strings.Split(c.Values[0], ",")
			}
			for _, v := range c.Values {
				if utf8.RuneCountInString(v) > 255 || v == "" && f.source.id == 0 || (f.Type == "boolean" || c.Key == "availability") && v != "1" && v != "0" {
					return nil, ErrFilter
				}
				f.selected[f.fold(v)] = true
			}
			total += len(f.selected)
			if len(f.selected) == 0 || len(f.selected) > 50 || total > 100 {
				return nil, ErrFilter
			}
		}
	}
	return fs, nil
}

func (f *field) fold(v string) string {
	if strings.HasPrefix(f.Key, "option:") {
		return strings.ToLower(v)
	}
	return v
}

func (f *field) intern(raw, name string, id int64) *value {
	k := f.fold(raw)
	v := f.values[k]
	if v == nil {
		v = &value{FacetValue: data.FacetValue{Value: raw, Label: name}, selected: f.selected[k], source: f.source}
		if f.Type == "price" || f.Type == "number" {
			v.number, _ = new(big.Rat).SetString(raw)
			v.selected = (f.low == nil || v.number.Cmp(f.low) >= 0) && (f.high == nil || v.number.Cmp(f.high) <= 0)
		}
		if v.source.kind == "metafield_definition" {
			v.source.kind = "metafield_value"
		}
		v.source.raw = raw
		f.values[k] = v
	}
	if id != 0 && (v.source.kind != "product_option_value" || id < v.source.id) {
		v.Value = raw
		v.Label = name
		v.source = label{"product_option_value", id, raw}
	}
	return v
}

func (f *field) count(v *value, product int64) {
	if v.lastProduct == product {
		return
	}
	v.lastProduct = product
	v.Count++
	if v.number != nil {
		if f.smallest == nil || v.number.Cmp(f.smallest.number) < 0 {
			f.smallest = v
		}
		if f.largest == nil || v.number.Cmp(f.largest.number) > 0 {
			f.largest = v
		}
	}
}

func (f *field) visible() []*value {
	if f.Type == "price" || f.Type == "number" {
		if f.smallest != nil {
			f.Min = f.smallest.Value
			f.Max = f.largest.Value
		}
		return nil
	}
	var vs []*value
	for _, v := range f.values {
		if v.Count > 0 || v.selected || f.Key == "availability" {
			vs = append(vs, v)
		}
	}
	slices.SortFunc(vs, func(a, b *value) int {
		if a.selected != b.selected {
			if a.selected {
				return -1
			}
			return 1
		}
		if f.Key == "availability" || f.Type == "boolean" {
			return strings.Compare(b.Value, a.Value)
		}
		return strings.Compare(a.Value, b.Value)
	})
	f.Truncated = len(vs) > 100
	return vs[:min(100, len(vs))]
}

func (q *Queries) translate(ctx context.Context, market, locale string, keys []label) (map[label]string, error) {
	a := LabelsParams{MarketID: market, Locale: locale}
	for _, k := range keys {
		if k.id != 0 {
			a.Kinds = append(a.Kinds, k.kind)
			a.Ids = append(a.Ids, k.id)
			a.RawValues = append(a.RawValues, k.raw)
		}
	}
	out := map[label]string{}
	if len(a.Ids) == 0 {
		return out, nil
	}
	rows, err := q.Labels(ctx, a)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[label{r.Kind, r.ID, r.Raw}] = r.Value
	}
	return out, nil
}

func (q *Queries) facets(ctx context.Context, fs *filters, market, locale string) ([]data.Facet, error) {
	var labels []label
	values := make(map[*field][]*value)
	for _, f := range fs.ordered {
		if f.source.id != 0 {
			labels = append(labels, f.source)
		}
		values[f] = f.visible()
		for _, v := range values[f] {
			labels = append(labels, v.source)
		}
	}
	texts, err := q.translate(ctx, market, locale, labels)
	if err != nil {
		return nil, err
	}
	out := []data.Facet{}
	for _, f := range fs.ordered {
		if t := texts[f.source]; f.source.id != 0 && !f.custom && t != "" {
			f.Label = t
		}
		for _, v := range values[f] {
			if t := texts[v.source]; t != "" {
				v.Label = t
			}
			f.Values = append(f.Values, v.FacetValue)
		}
		out = append(out, f.Facet)
	}
	return out, nil
}

// A single submitted value can itself contain commas. Resolve it against
// visible source values before treating it as a series of alternatives.
func (fs *filters) resolveLists() error {
	total := 0
	for _, f := range fs.ordered {
		if len(f.selected) == 1 {
			for raw := range f.selected {
				if f.values[raw] != nil || !strings.Contains(raw, ",") {
					break
				}
				f.selected = map[string]bool{}
				for _, part := range strings.Split(raw, ",") {
					if part == "" && f.source.kind != "metafield_definition" {
						return ErrFilter
					}
					f.selected[part] = true
					if v := f.values[part]; v != nil {
						v.selected = true
					}
				}
			}
		}
		total += len(f.selected)
		if len(f.selected) > 50 || total > 100 {
			return ErrFilter
		}
	}
	return nil
}
