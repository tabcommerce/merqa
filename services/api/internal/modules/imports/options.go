package imports

import (
	"cmp"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

type taxonomyTerm struct {
	ID                   json.Number
	Taxonomy, Name, Slug string
	Label                string            `json:"taxonomy_label"`
	OrderBy              string            `json:"taxonomy_orderby"`
	Order                int               `json:"term_order"`
	TermID               json.Number       `json:"term_id"`
	Labels               []translatedLabel `json:"taxonomy_labels,omitempty"`
}
type translatedLabel struct{ Locale, Value string }
type wooAttribute struct {
	Values      []string
	Name, Value string
	Variation   sourceText `json:"is_variation"`
	Visible     sourceText `json:"is_visible"`
	Taxonomy    sourceText `json:"is_taxonomy"`
	Position    json.Number
}
type axisValue struct {
	Name, Slug string
	Term       int64
}
type axis struct {
	Key, Name string
	Visible   bool
	Values    []axisValue
	Unmapped  int               `json:",omitempty"`
	Labels    []translatedLabel `json:",omitempty"`
}
type optionPlan struct {
	// Only the job that created the product may draft it on a later page.
	DraftOnOverflow bool `json:",omitempty"`
	// A later variations page can withdraw this product from URL coverage.
	URLCounted bool `json:",omitempty"`
	URLCovered bool `json:",omitempty"`
	Axes       []axis
	Reason     string
	Written    int
	// Mixed-radix option index -> first concrete target. Preview stores zero
	// because it only needs occupancy, not the order-line receipt target.
	Owners map[int]int64 `json:",omitempty"`
}
type productAttributes struct {
	optionPlan
	Specifications []axis
}

func (j *Job) indexTerm(raw json.RawMessage) error {
	var term taxonomyTerm
	if err := json.Unmarshal(raw, &term); err != nil {
		return err
	}
	id, err := term.ID.Int64()
	if err != nil {
		return err
	}
	if j.Kind == JobPreview {
		term.Labels = nil
	}
	if j.AttributeTerms == nil {
		j.AttributeTerms = map[int64]taxonomyTerm{}
	}
	j.AttributeTerms[id] = term
	return nil
}

func displayName(name string) string {
	name = strings.TrimSpace(name)
	if !strings.HasPrefix(name, "pa_") {
		return name
	}
	words := strings.FieldsFunc(name[3:], func(r rune) bool { return r == '_' || r == '-' })
	for i, w := range words {
		r := []rune(w)
		r[0] = unicode.ToUpper(r[0])
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}

func compareTerms(a, b taxonomyTerm) int {
	switch a.OrderBy {
	case "id":
		x, _ := a.TermID.Int64()
		y, _ := b.TermID.Int64()
		if n := cmp.Compare(x, y); n != 0 {
			return n
		}
	case "name_num":
		x, _ := strconv.ParseFloat(a.Name, 64)
		y, _ := strconv.ParseFloat(b.Name, 64)
		if n := cmp.Compare(x, y); n != 0 {
			return n
		}
	case "name":
	default:
		if n := cmp.Compare(a.Order, b.Order); n != 0 {
			return n
		}
	}
	return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
}

func (j *Job) classify(raw json.RawMessage) (productAttributes, error) {
	var item struct {
		ID                json.Number
		Type              string
		Attributes, Terms json.RawMessage
	}
	var result productAttributes
	if err := json.Unmarshal(raw, &item); err != nil {
		return result, err
	}
	var attrs map[string]wooAttribute
	var refs map[string][]int64
	if len(item.Attributes) > 0 && item.Attributes[0] == '{' {
		if err := json.Unmarshal(item.Attributes, &attrs); err != nil {
			return result, err
		}
	}
	if len(item.Terms) > 0 && item.Terms[0] == '{' {
		if err := json.Unmarshal(item.Terms, &refs); err != nil {
			return result, err
		}
	}
	keys := slices.Sorted(maps.Keys(attrs))
	slices.SortStableFunc(keys, func(a, b string) int {
		x, _ := attrs[a].Position.Int64()
		y, _ := attrs[b].Position.Int64()
		return cmp.Compare(x, y)
	})
	specIndex := map[string]int{}
	for _, key := range keys {
		attr := attrs[key]
		a := axis{Key: key, Name: displayName(attr.Name), Visible: attr.Visible == "1"}
		if a.Name == "" {
			a.Name = displayName(key)
		}
		if attr.Taxonomy == "1" || (attr.Taxonomy == "" && strings.HasPrefix(key, "pa_")) {
			var terms []taxonomyTerm
			for _, id := range refs[key] {
				t, ok := j.AttributeTerms[id]
				if !ok || t.Taxonomy != key {
					return result, errors.New("unknown attribute term")
				}
				terms = append(terms, t)
			}
			slices.SortStableFunc(terms, compareTerms)
			for _, t := range terms {
				id, _ := t.ID.Int64()
				if label := displayName(t.Label); label != "" {
					a.Name = label
				}
				if len(t.Labels) > 0 {
					a.Labels = t.Labels
				}
				a.Values = append(a.Values, axisValue{strings.TrimSpace(t.Name), t.Slug, id})
			}
		} else {
			values := attr.Values
			if values == nil {
				values = strings.Split(attr.Value, "|")
			}
			for _, v := range values {
				if v = strings.TrimSpace(v); v != "" {
					a.Values = append(a.Values, axisValue{v, v, 0})
				}
			}
		}
		if item.Type == "variable" && attr.Variation == "1" {
			result.Axes = append(result.Axes, a)
			if len(a.Values) > 100 {
				result.Reason = "too_many_option_values"
			}
			if len(a.Values) == 0 {
				result.Reason = "missing_option_values"
			}
		} else if len(a.Values) > 0 {
			// The same display name can be a local and a taxonomy attribute.
			// One definition yields one ordered list per product.
			folded := strings.ToLower(a.Name)
			if i, found := specIndex[folded]; found {
				spec := &result.Specifications[i]
				spec.Visible = spec.Visible || a.Visible
				spec.Values = append(spec.Values, a.Values...)
				// Do not choose between two taxonomy registrations merged into a single definition.
				if len(a.Labels) > 0 {
					if len(spec.Labels) > 0 || spec.Unmapped > 0 {
						spec.Unmapped += len(spec.Labels) + len(a.Labels)
						spec.Labels = nil
					} else {
						spec.Labels = a.Labels
					}
				}
			} else {
				specIndex[folded] = len(result.Specifications)
				result.Specifications = append(result.Specifications, a)
			}
		}
	}
	if len(result.Axes) > 3 {
		result.Reason = "too_many_options"
	}
	if item.Type == "variable" {
		if j.OptionPlans == nil {
			j.OptionPlans = map[string]*optionPlan{}
		}
		// Persist only what later variation pages need, never per-product translations.
		plan := &optionPlan{Reason: result.Reason}
		if plan.Reason == "" {
			for _, a := range result.Axes {
				plan.Axes = append(plan.Axes, axis{Key: a.Key, Name: a.Name, Values: a.Values})
			}
		}
		j.OptionPlans[item.ID.String()] = plan
	}
	return result, nil
}

func (p productAttributes) counts(counts map[string]int64) {
	if len(p.Specifications) > 0 {
		counts["specification"] += int64(len(p.Specifications))
	}
	if p.Reason == "" {
		for _, a := range p.Axes {
			counts["option_value"] += int64(len(a.Values))
		}
	}
}
func (p optionPlan) names() string {
	var names []string
	for _, a := range p.Axes {
		names = append(names, a.Name)
	}
	return strings.Join(names, ", ")
}

type expansion struct {
	Count  int
	Reason string
	Keys   []int
	Owner  int64
	Axes   []axis
}

func (j *Job) expand(raw json.RawMessage) (expansion, error) {
	var item struct {
		Parent   json.Number `json:"parent_id"`
		Options  json.RawMessage
		AllowAny bool `json:"allow_any"`
	}
	var e expansion
	if err := json.Unmarshal(raw, &item); err != nil {
		return e, err
	}
	p := j.OptionPlans[item.Parent.String()]
	if p == nil || p.Reason != "" || len(p.Axes) == 0 {
		return e, nil
	}
	var options map[string]string
	if len(item.Options) > 0 && item.Options[0] == '{' {
		if err := json.Unmarshal(item.Options, &options); err != nil {
			return e, err
		}
	}
	e.Axes = p.Axes
	choices := make([][]int, len(p.Axes))
	total := 1
	for i, a := range p.Axes {
		value, present := options[a.Key]
		if !present && !item.AllowAny && len(a.Values) != 1 {
			return e, errors.New("missing variation selection")
		}
		for n, v := range a.Values {
			if value == "" || strings.EqualFold(v.Slug, strings.TrimSpace(value)) {
				choices[i] = append(choices[i], n)
			}
		}
		if len(choices[i]) == 0 {
			return e, errors.New("unknown variation selection")
		}
		total *= len(choices[i])
	}
	if p.Owners == nil {
		p.Owners = map[int]int64{}
	}
	// Stop as soon as the remaining capacity is exceeded. Even a wildcard
	// spanning a million choices needs at most 2049 probes.
	remaining := 2048 - p.Written
	for n := 0; n < total; n++ {
		index, key, stride := n, 0, 1
		for i := len(choices) - 1; i >= 0; i-- {
			key += choices[i][index%len(choices[i])] * stride
			index /= len(choices[i])
			stride *= len(p.Axes[i].Values)
		}
		if owner, taken := p.Owners[key]; taken {
			if n == 0 {
				e.Owner = owner
			}
			continue
		}
		e.Keys = append(e.Keys, key)
		if len(e.Keys) > remaining {
			if remaining == 0 {
				e.Keys = nil
				e.Reason = "too_many_variants"
			} else {
				e.Keys = e.Keys[:1]
				e.Reason = "variant_any_unexpanded"
			}
			break
		}
	}
	if len(e.Keys) == 0 && e.Reason == "" {
		e.Reason = "variant_fully_covered"
	}
	for _, key := range e.Keys {
		p.Owners[key] = 0
	}
	e.Count = len(e.Keys)
	p.Written += e.Count
	return e, nil
}
func (e expansion) row(raw json.RawMessage, n int) (json.RawMessage, error) {
	var row map[string]json.RawMessage
	if err := json.Unmarshal(raw, &row); err != nil {
		return nil, err
	}
	if n > 0 {
		delete(row, "sku")
	}
	if e.Reason != "" {
		row["post_status"] = json.RawMessage(`"private"`)
	}
	values := map[string]string{}
	n = e.Keys[n]
	for i := len(e.Axes) - 1; i >= 0; i-- {
		choices := e.Axes[i].Values
		values[e.Axes[i].Name] = choices[n%len(choices)].Name
		n /= len(choices)
	}
	row["options"], _ = json.Marshal(values)
	return json.Marshal(row)
}
