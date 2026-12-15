package refs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"tabcommerce.io/themeproto/values"
)

type DataField struct {
	Type     string                 `json:"type"`
	IsList   bool                   `json:"is_list"`
	Value    interface{}            `json:"value"`
	PageInfo map[string]interface{} `json:"page_info,omitempty"`
}
type DataNode struct {
	Kind   string                 `json:"kind"`
	ID     string                 `json:"id"`
	System map[string]interface{} `json:"system"`
	Fields map[string]DataField   `json:"fields"`
}
type DataGraph struct {
	Version     int                 `json:"version"`
	Roots       map[string]*string  `json:"roots"`
	Nodes       map[string]DataNode `json:"nodes"`
	CachePolicy string              `json:"cache_policy"`
}

// Decode arbitrary JSON fields without rounding large integers or decimals.
func (g *DataGraph) UnmarshalJSON(raw []byte) error {
	type plain DataGraph
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	return decoder.Decode((*plain)(g))
}

// projector turns graph nodes into Liquid values. Declared plans and the open fields of the page's
// products share it, so a field renders the same whichever way it reached the page.
type projector struct {
	wrap  func(values.Metafield) any
	image func(values.Image) any
	graph *DataGraph
	count int
}

// node projects the node under key: the selected paths, or with all every field of the node with
// its reference targets projected one hop (their own fields are not followed). A missing node is a
// target the shopper may not see and projects to nil.
func (p *projector) node(key string, paths [][]DataStep, all bool) (map[string]interface{}, error) {
	node, ok := p.graph.Nodes[key]
	if !ok {
		return nil, nil
	}
	p.count++
	if p.count > 10000 {
		return nil, fmt.Errorf("custom data projection budget exceeded")
	}
	out := map[string]interface{}{"system": node.System}
	if node.Kind != "metaobject" {
		// A native target reads like its own drop: product.metafields.custom.pairs_with.value.title.
		for k, v := range dataMap(node.System["resource"]) {
			if k == "featured_image" || k == "image" {
				if img := dataMap(v); img != nil {
					v = p.projectImage(img)
				}
			}
			out[k] = v
		}
		out["system"] = node.System
	}
	fields := map[string][][]DataStep{}
	if all {
		for name := range node.Fields {
			fields[name] = nil
		}
	}
	for _, path := range paths {
		if len(path) == 0 {
			continue
		}
		step := path[0]
		if step.OnType != "" && node.System["type"] != step.OnType {
			continue
		}
		name := step.Key
		if step.Namespace != "" {
			name = step.Namespace + "." + name
		}
		fields[name] = append(fields[name], path[1:])
	}
	for name, children := range fields {
		f, ok := node.Fields[name]
		if !ok {
			continue
		}
		field, err := p.field(f, children)
		if err != nil {
			return nil, err
		}
		if node.Kind == "metaobject" {
			out[name] = field
			continue
		}
		ns, key, ok := strings.Cut(name, ".")
		if !ok {
			continue
		}
		m := dataMap(out["metafields"])
		if m == nil {
			m = map[string]interface{}{}
			out["metafields"] = m
		}
		n := dataMap(m[ns])
		if n == nil {
			n = map[string]interface{}{}
			m[ns] = n
		}
		n[key] = field
	}
	return out, nil
}

// field is one field's Liquid value: {type, is_list, value}, a reference's value being its projected
// target (nil, or left out of a list, when the target is not in the graph).
func (p *projector) field(f DataField, children [][]DataStep) (any, error) {
	value := f.Value
	if strings.HasSuffix(f.Type, "_reference") {
		convert := func(v interface{}) (interface{}, error) {
			r, ok := ParseRef(v)
			if !ok {
				return nil, nil
			}
			x, err := p.node(ResourceKey(r.Kind, r.ID), children, false)
			if x == nil {
				return nil, err
			}
			return x, err
		}
		if f.IsList {
			list, _ := value.([]interface{})
			items := make([]interface{}, 0, len(list))
			for _, v := range list {
				x, err := convert(v)
				if err != nil {
					return nil, err
				}
				if x != nil {
					items = append(items, x)
				}
			}
			value = items
		} else {
			x, err := convert(value)
			if err != nil {
				return nil, err
			}
			value = x
		}
	} else {
		value = typedValue(f.Type, value)
	}
	field := values.Metafield{"type": f.Type, "is_list": f.IsList, "value": ShopifyMetafieldValue(f.Type, value)}
	if f.PageInfo != nil {
		field["page_info"] = f.PageInfo
	}
	if f.Type == "rich_text_field" {
		safe, err := CustomRichText(f.Value)
		if err != nil {
			return nil, err
		}
		field["safe_html"] = safe
	}
	if p.wrap != nil {
		return p.wrap(field), nil
	}
	return field, nil
}

// typedValue gives numbers their Liquid type whether the graph was built in this process or decoded
// from JSON: integers int64, decimals float64.
func typedValue(typ string, v interface{}) interface{} {
	switch x := v.(type) {
	case []interface{}:
		out := make([]interface{}, len(x))
		for i := range x {
			out[i] = typedValue(typ, x[i])
		}
		return out
	case json.Number:
		if typ == "number_integer" {
			if n, err := x.Int64(); err == nil {
				return n
			}
		}
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	case float64:
		if typ == "number_integer" && x == math.Trunc(x) && math.Abs(x) < 1<<53 {
			return int64(x)
		}
	case int:
		if typ == "number_decimal" {
			return float64(x)
		}
		return int64(x)
	case int64:
		if typ == "number_decimal" {
			return float64(x)
		}
	}
	return v
}

// NodeMetafields is the Liquid metafields map (namespace → key → field) of every field the graph
// holds for the node under key, references projected one hop; nil when the node has none.
func NodeMetafields(graph *DataGraph, key string) (map[string]interface{}, error) {
	return NodeMetafieldsWith(nil, nil, graph, key)
}
func NodeMetafieldsWith(wrap func(values.Metafield) any, image func(values.Image) any, graph *DataGraph, key string) (map[string]interface{}, error) {
	if graph == nil {
		return nil, nil
	}
	p := &projector{graph: graph, wrap: wrap, image: image}
	out, err := p.node(key, nil, true)
	if err != nil || out == nil {
		return nil, err
	}
	return dataMap(out["metafields"]), nil
}

// MergeMetafields copies the fields of src into dst by namespace and key; src wins.
func MergeMetafields(dst, src map[string]interface{}) map[string]interface{} {
	if len(src) == 0 {
		return dst
	}
	if dst == nil {
		dst = map[string]interface{}{}
	}
	for ns, fields := range src {
		target := dataMap(dst[ns])
		if target == nil {
			target = map[string]interface{}{}
			dst[ns] = target
		}
		for k, v := range dataMap(fields) {
			target[k] = v
		}
	}
	return dst
}

// ApplyDataGraph projects only declared finite paths, preserving shared graph
// storage without recursively expanding every reachable edge or cycle.
func ApplyDataGraph(globals values.Bindings, plan *DataPlan, graph *DataGraph) error {
	return ApplyDataGraphWith(nil, nil, globals, plan, graph)
}
func ApplyDataGraphWith(wrap func(values.Metafield) any, image func(values.Image) any, globals values.Bindings, plan *DataPlan, graph *DataGraph) error {
	if plan == nil {
		return nil
	}
	if graph == nil || graph.Version != 1 || graph.CachePolicy != "no-store" {
		return fmt.Errorf("custom data capability unavailable")
	}
	groups := map[string][][]DataStep{}
	for _, s := range plan.Selections {
		key := ResourceKey(s.Root.Kind, s.Root.ID)
		groups[key] = append(groups[key], s.Path)
	}
	p := &projector{graph: graph, wrap: wrap, image: image}
	project := func(key string, paths [][]DataStep) (map[string]interface{}, error) { return p.node(key, paths, false) }
	for root, paths := range groups {
		if root == ResourceKey("product", ListedID) {
			continue
		}
		target := graph.Roots[root]
		var projected map[string]interface{}
		if target != nil {
			var err error
			projected, err = project(*target, paths)
			if err != nil {
				return err
			}
		}
		kind, id, _ := strings.Cut(root, ":")
		if kind == "metaobject" && id == "current" {
			globals[kind] = projected
		} else if id == "current" || kind == "shop" {
			existing := dataMap(globals[kind])
			if existing == nil {
				continue
			}
			existing["metafields"] = map[string]interface{}{}
			if projected != nil {
				existing["metafields"] = projected["metafields"]
			}
		} else {
			resources := dataMap(globals[ResourcesBinding])
			if resources == nil {
				resources = map[string]interface{}{}
				globals[ResourcesBinding] = resources
			}
			existing := dataMap(resources[root])
			if existing != nil && kind != "metaobject" {
				existing["metafields"] = map[string]interface{}{}
				if projected != nil {
					existing["metafields"] = projected["metafields"]
				}
			} else {
				resources[root] = projected
			}
		}
	}
	if paths, ok := groups[ResourceKey("product", ListedID)]; ok {
		// Listed products have no single root; every product node carries its
		// selected fields and is exposed by product resource key.
		resources := dataMap(globals[ResourcesBinding])
		if resources == nil {
			resources = map[string]interface{}{}
			globals[ResourcesBinding] = resources
		}
		keys := make([]string, 0, len(graph.Nodes))
		for key := range graph.Nodes {
			if strings.HasPrefix(key, "product:") {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		for _, key := range keys {
			projected, err := project(key, paths)
			if err != nil {
				return err
			}
			if projected == nil || projected["metafields"] == nil {
				continue
			}
			if existing := dataMap(resources[key]); existing != nil {
				merged := dataMap(existing["metafields"])
				if merged == nil {
					merged = map[string]interface{}{}
					existing["metafields"] = merged
				}
				for ns, fields := range dataMap(projected["metafields"]) {
					target := dataMap(merged[ns])
					if target == nil {
						target = map[string]interface{}{}
						merged[ns] = target
					}
					for k, v := range dataMap(fields) {
						target[k] = v
					}
				}
			} else {
				resources[key] = projected
			}
		}
	}
	return nil
}

func dataMap(v interface{}) map[string]interface{} {
	switch x := v.(type) {
	case map[string]interface{}:
		return x
	case values.Metafield:
		return x
	case interface{ ToLiquid() interface{} }:
		return dataMap(x.ToLiquid())
	}
	return nil
}

func (p *projector) projectImage(m map[string]any) any {
	img := ProjectImage(m)
	if img == nil {
		return nil
	}
	if p.image != nil {
		return p.image(img)
	}
	return img
}

func ProjectImage(resource map[string]any) values.Image {
	src, _ := resource["src"].(string)
	if !CustomDataURL(src, false) {
		return nil
	}
	out := values.Image{}
	for k, v := range resource {
		out[k] = v
	}
	out["variants"] = out["sizes"]
	if w, ok := toFloat(out["width"]); ok {
		if h, ok := toFloat(out["height"]); ok && h > 0 {
			out["aspect_ratio"] = w / h
		}
	}
	return out
}
func toFloat(v interface{}) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case string:
		f, err := strconv.ParseFloat(n, 64)
		return f, err == nil
	default:
		return 0, false
	}
}
