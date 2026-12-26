// Package customgraph builds a storefront page's Custom Data graph (PageData.custom_data,
// custom-data-storefront.md): the open fields of every product and variant the page shows, and the
// finite paths a theme declares (its DataPlan). The Storefront and the API's developer page data
// build it here from their own snapshot of the store, so a theme sees the same data on the live
// store and in CLI preview; storefront.ApplyCustomData projects it into Liquid.
package customgraph

import (
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"tabcommerce.io/domain/storefront/data"
	themerefs "tabcommerce.io/themeproto/refs"
	themevalues "tabcommerce.io/themeproto/values"
)

const (
	// MaxOpenTargets bounds the distinct targets of one kind the open fields of a page's products
	// resolve; further targets render like hidden ones, so a page stays one bounded read.
	MaxOpenTargets = 100
	maxVisited     = 500  // resources one declared plan may visit
	maxFields      = 2000 // fields one declared plan may read
	defaultWindow  = 24
	maxWindow      = 50
)

var (
	// ErrBudget fails the whole page: a declared plan read more than its budget allows.
	ErrBudget = errors.New("custom data query budget exceeded")
	// ErrInvalid is a declared selection this projection cannot answer.
	ErrInvalid = errors.New("invalid custom data query")
)

// NativeField is one stored value of a product or variant field the merchant opened to the online
// store. Value is the raw stored JSON.
type NativeField struct {
	Name       string
	Positioned bool
	OwnerKind  string
	OwnerID    int64
	Namespace  string
	Key        string
	Type       string
	List       bool
	Value      json.RawMessage
}

// Metaobject is an active entry of a public definition with its public fields.
type Metaobject struct {
	ID     int64
	Type   string
	Handle string
	URL    string
	Fields []MetaobjectField
}

// MetaobjectField is a public field: Text for a text field, Targets (visible entries, stored order)
// for a reference.
type MetaobjectField struct {
	Key     string
	Type    string
	List    bool
	Text    string
	Targets []int64
}

// Source reads the store inside the caller's snapshot. Every method answers only what a shopper of
// the selected market may see: a product, variant, page, article, collection or entry it does not
// return is hidden.
type Source interface {
	NativeFields(products, variants []int64) ([]NativeField, error)
	Products(ids []int64) ([]data.Product, error)
	// VariantProducts names the product of each variant.
	VariantProducts(variants []int64) (map[int64]int64, error)
	Content(pages, articles []int64) ([]data.Page, []data.Article, error)
	Collections(ids []int64) ([]data.Collection, error)
	Metaobjects(ids []int64) ([]Metaobject, error)
}

type ref struct {
	kind string
	id   int64
}

func (r ref) key() string { return themerefs.ResourceKey(r.kind, strconv.FormatInt(r.id, 10)) }

func (r ref) value() map[string]interface{} {
	return map[string]interface{}{"kind": r.kind, "id": strconv.FormatInt(r.id, 10)}
}

type builder struct {
	specifications map[string][]data.Specification
	src            Source
	g              *themerefs.DataGraph
	loaded         map[string]bool  // product and variant nodes whose fields were read
	refs           map[string][]ref // stored references of a node field (node key + "\x00" + field name)
	plan           map[string]bool  // resources a declared plan visited
	fields         int
}

// Build answers the page's graph. It returns nil when the page shows no custom data and declares
// none.
func Build(src Source, page *data.PageData, plan *themerefs.DataPlan) (*themerefs.DataGraph, error) {
	b := &builder{specifications: map[string][]data.Specification{}, src: src, loaded: map[string]bool{}, refs: map[string][]ref{}, plan: map[string]bool{},
		g: &themerefs.DataGraph{Version: 1, CachePolicy: "no-store", Roots: map[string]*string{}, Nodes: map[string]themerefs.DataNode{}}}
	if err := b.open(page); err != nil {
		return nil, err
	}
	if plan != nil {
		if err := b.declared(page, plan); err != nil {
			return nil, err
		}
	}
	if plan == nil {
		shown := false
		for _, n := range b.g.Nodes {
			shown = shown || len(n.Fields) > 0
		}
		if !shown {
			return nil, nil
		}
	}
	var projectionErr error
	EachProduct(page, func(p *data.Product) {
		key := themerefs.ResourceKey("product", p.ID)
		p.Specifications = nil
		if projectionErr != nil || len(b.specifications[key]) == 0 {
			return
		}
		fields, e := themerefs.NodeMetafields(b.g, key)
		if e != nil {
			projectionErr = e
			return
		}
		for _, spec := range b.specifications[key] {
			ns, k, _ := strings.Cut(spec.Key, ".")
			space, _ := fields[ns].(map[string]any)
			field, _ := space[k].(themevalues.Metafield)
			spec.Value = field["value"]
			list, isList := spec.Value.([]any)
			if spec.Value != nil && spec.Value != "" && (!isList || len(list) > 0) {
				p.Specifications = append(p.Specifications, spec)
			}
		}
	})
	return b.g, projectionErr
}

// EachProduct visits every product a page shows: the route's product with its related and
// complementary products, listings, and product and collection resources.
func EachProduct(page *data.PageData, f func(*data.Product)) {
	each := func(list []data.Product) {
		for i := range list {
			f(&list[i])
		}
	}
	if page.Product != nil {
		f(page.Product)
		each(page.Product.Related)
		each(page.Product.Complementary)
	}
	if page.Collection != nil {
		each(page.Collection.Products)
	}
	each(page.Resources.Products)
	for i := range page.Resources.Collections {
		each(page.Resources.Collections[i].Products)
	}
}

// open adds every product and variant the page shows with all its open fields, and resolves their
// references one hop.
func (b *builder) open(page *data.PageData) error {
	var products, variants []int64
	EachProduct(page, func(p *data.Product) {
		key := themerefs.ResourceKey("product", p.ID)
		if _, seen := b.g.Nodes[key]; seen {
			return
		}
		b.addProduct(*p)
		if id, err := strconv.ParseInt(p.ID, 10, 64); err == nil {
			products = append(products, id)
		}
		for _, v := range p.Variants {
			if id, err := strconv.ParseInt(v.ID, 10, 64); err == nil && v.ID != p.ID {
				variants = append(variants, id)
			}
		}
	})
	if len(products) == 0 {
		return nil
	}
	keys, err := b.readFields(products, variants)
	if err != nil {
		return err
	}
	wanted := map[string][]int64{}
	seen := map[ref]bool{}
	for _, k := range keys {
		for _, r := range b.refs[k] {
			if !seen[r] && len(wanted[r.kind]) < MaxOpenTargets {
				seen[r] = true
				wanted[r.kind] = append(wanted[r.kind], r.id)
			}
		}
	}
	if err := b.resolve(wanted); err != nil {
		return err
	}
	for _, k := range keys {
		b.settle(k, 0)
	}
	return nil
}

// readFields reads the open fields of products and variants already in the graph and answers the
// keys (node key + field) of their reference fields.
func (b *builder) readFields(products, variants []int64) ([]string, error) {
	for _, id := range products {
		b.loaded[ref{"product", id}.key()] = true
	}
	for _, id := range variants {
		b.loaded[ref{"variant", id}.key()] = true
	}
	rows, err := b.src.NativeFields(products, variants)
	if err != nil {
		return nil, err
	}
	var refFields []string
	for _, r := range rows {
		key := ref{r.OwnerKind, r.OwnerID}.key()
		node, ok := b.g.Nodes[key]
		if !ok {
			continue
		}
		field, refs, ok := decode(r)
		if !ok {
			continue
		}
		name := r.Namespace + "." + r.Key
		if r.Positioned && r.OwnerKind == "product" {
			b.specifications[key] = append(b.specifications[key], data.Specification{Key: name, Name: r.Name, Type: r.Type, IsList: r.List})
		}
		if node.Fields == nil {
			node.Fields = map[string]themerefs.DataField{}
		}
		node.Fields[name] = field
		b.g.Nodes[key] = node
		if refs != nil {
			b.refs[key+"\x00"+name] = refs
			refFields = append(refFields, key+"\x00"+name)
		}
		if b.plan[key] {
			b.fields++
		}
	}
	return refFields, nil
}

// settle keeps a reference field's visible targets in stored order, at most window of them when a
// declared list step asks for a window (0: all).
func (b *builder) settle(fieldKey string, window int) {
	key, name, _ := strings.Cut(fieldKey, "\x00")
	node := b.g.Nodes[key]
	f, ok := node.Fields[name]
	if !ok {
		return
	}
	visible := make([]interface{}, 0, len(b.refs[fieldKey]))
	for _, r := range b.refs[fieldKey] {
		if _, shown := b.g.Nodes[r.key()]; shown {
			visible = append(visible, r.value())
		}
	}
	switch {
	case !f.IsList && len(visible) > 0:
		f.Value = visible[0]
	case !f.IsList:
		f.Value = nil
	case window > 0:
		more := len(visible) > window
		f.Value = visible[:min(window, len(visible))]
		f.PageInfo = map[string]interface{}{"has_next_page": more, "end_cursor": nil}
	default:
		f.Value = visible
	}
	node.Fields[name] = f
}

// resolve adds the visible targets of wanted (kind → ids) not yet in the graph, without fields.
func (b *builder) resolve(wanted map[string][]int64) error {
	missing := func(kind string) []int64 {
		var out []int64
		for _, id := range wanted[kind] {
			if _, ok := b.g.Nodes[ref{kind, id}.key()]; !ok && !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
		return out
	}
	productIDs := missing("product")
	parents := map[int64][]int64{}
	if ids := missing("variant"); len(ids) > 0 {
		owners, err := b.src.VariantProducts(ids)
		if err != nil {
			return err
		}
		for variant, product := range owners {
			parents[product] = append(parents[product], variant)
		}
	}
	load := slices.Clone(productIDs)
	for id := range parents {
		if !slices.Contains(load, id) {
			load = append(load, id)
		}
	}
	if len(load) > 0 {
		products, err := b.src.Products(load)
		if err != nil {
			return err
		}
		for _, p := range products {
			id, _ := strconv.ParseInt(p.ID, 10, 64)
			if slices.Contains(productIDs, id) {
				b.addProduct(p)
			}
			for _, v := range p.Variants {
				vid, _ := strconv.ParseInt(v.ID, 10, 64)
				if slices.Contains(parents[id], vid) && v.ID != p.ID {
					b.g.Nodes[ref{"variant", vid}.key()] = themerefs.DataNode{Kind: "variant", ID: v.ID, System: variantSystem(v, p), Fields: map[string]themerefs.DataField{}}
				}
			}
		}
	}
	if pages, articles := missing("page"), missing("article"); len(pages)+len(articles) > 0 {
		ps, as, err := b.src.Content(pages, articles)
		if err != nil {
			return err
		}
		for _, p := range ps {
			b.g.Nodes[themerefs.ResourceKey("page", p.ID)] = themerefs.DataNode{Kind: "page", ID: p.ID, System: pageSystem(p), Fields: map[string]themerefs.DataField{}}
		}
		for _, a := range as {
			b.g.Nodes[themerefs.ResourceKey("article", a.ID)] = themerefs.DataNode{Kind: "article", ID: a.ID, System: articleSystem(a), Fields: map[string]themerefs.DataField{}}
		}
	}
	if ids := missing("collection"); len(ids) > 0 {
		cs, err := b.src.Collections(ids)
		if err != nil {
			return err
		}
		for _, c := range cs {
			b.g.Nodes[themerefs.ResourceKey("collection", c.ID)] = themerefs.DataNode{Kind: "collection", ID: c.ID, System: collectionSystem(c), Fields: map[string]themerefs.DataField{}}
		}
	}
	if ids := missing("metaobject"); len(ids) > 0 {
		entries, err := b.src.Metaobjects(ids)
		if err != nil {
			return err
		}
		for _, m := range entries {
			b.addMetaobject(m)
		}
	}
	return nil
}

func (b *builder) addProduct(p data.Product) {
	b.g.Nodes[themerefs.ResourceKey("product", p.ID)] = themerefs.DataNode{Kind: "product", ID: p.ID, System: productSystem(p), Fields: map[string]themerefs.DataField{}}
	for _, v := range p.Variants {
		if v.ID != p.ID {
			b.g.Nodes[themerefs.ResourceKey("variant", v.ID)] = themerefs.DataNode{Kind: "variant", ID: v.ID, System: variantSystem(v, p), Fields: map[string]themerefs.DataField{}}
		}
	}
}

func (b *builder) addMetaobject(m Metaobject) {
	key := ref{"metaobject", m.ID}.key()
	node := themerefs.DataNode{Kind: "metaobject", ID: strconv.FormatInt(m.ID, 10), Fields: map[string]themerefs.DataField{},
		System: map[string]interface{}{"id": strconv.FormatInt(m.ID, 10), "type": m.Type, "handle": m.Handle, "url": m.URL}}
	for _, f := range m.Fields {
		if !strings.HasSuffix(f.Type, "_reference") {
			node.Fields[f.Key] = themerefs.DataField{Type: f.Type, Value: f.Text}
			continue
		}
		refs := make([]ref, 0, len(f.Targets))
		for _, id := range f.Targets {
			refs = append(refs, ref{"metaobject", id})
		}
		b.refs[key+"\x00"+f.Key] = refs
		node.Fields[f.Key] = themerefs.DataField{Type: f.Type, IsList: f.List}
	}
	b.g.Nodes[key] = node
}

// declared answers a theme's DataPlan: each selection's root, then its path one depth at a time, every
// kind at a depth in one read.
func (b *builder) declared(page *data.PageData, plan *themerefs.DataPlan) error {
	type walk struct {
		key  string
		path []themerefs.DataStep
	}
	var frontier []walk
	static := map[string][]int64{}
	for _, s := range plan.Selections {
		if err := themerefs.ValidateDataSelection(s); err != nil {
			return ErrInvalid
		}
		if id, err := strconv.ParseInt(s.Root.ID, 10, 64); err == nil && s.Root.Kind != "shop" {
			static[s.Root.Kind] = append(static[s.Root.Kind], id)
		}
	}
	if err := b.resolve(static); err != nil {
		return err
	}
	for _, s := range plan.Selections {
		root := themerefs.ResourceKey(s.Root.Kind, s.Root.ID)
		var starts []string
		switch {
		case s.Root.Kind == "product" && s.Root.ID == themerefs.ListedID:
			b.g.Roots[root] = nil
			EachProduct(page, func(p *data.Product) { starts = append(starts, themerefs.ResourceKey("product", p.ID)) })
		case s.Root.Kind == "shop":
			key := themerefs.ResourceKey("shop", "0")
			if _, ok := b.g.Nodes[key]; !ok {
				b.g.Nodes[key] = themerefs.DataNode{Kind: "shop", ID: "0", System: map[string]interface{}{}, Fields: map[string]themerefs.DataField{}}
			}
			starts = []string{key}
		case s.Root.ID == "current":
			key, err := b.current(page, s.Root.Kind)
			if err != nil {
				return err
			}
			if key != "" {
				starts = []string{key}
			}
		default:
			if _, ok := b.g.Nodes[root]; ok {
				starts = []string{root}
			}
		}
		if s.Root.ID != themerefs.ListedID {
			if len(starts) == 1 {
				b.g.Roots[root] = &starts[0]
			} else if _, ok := b.g.Roots[root]; !ok {
				b.g.Roots[root] = nil
			}
		}
		for _, key := range starts {
			frontier = append(frontier, walk{key, s.Path})
		}
	}
	for len(frontier) > 0 {
		var products, variants []int64
		for _, w := range frontier {
			if err := b.visit(w.key); err != nil {
				return err
			}
			if b.loaded[w.key] {
				continue
			}
			kind, raw, _ := strings.Cut(w.key, ":")
			id, _ := strconv.ParseInt(raw, 10, 64)
			if kind == "product" && !slices.Contains(products, id) {
				products = append(products, id)
			} else if kind == "variant" && !slices.Contains(variants, id) {
				variants = append(variants, id)
			}
		}
		if len(products)+len(variants) > 0 {
			if _, err := b.readFields(products, variants); err != nil {
				return err
			}
		}
		type step struct {
			field  string
			window int
			rest   []themerefs.DataStep
		}
		var steps []step
		wanted := map[string][]int64{}
		for _, w := range frontier {
			s := w.path[0]
			if s.After != "" {
				return ErrInvalid
			}
			node := b.g.Nodes[w.key]
			if s.OnType != "" && node.System["type"] != s.OnType {
				continue
			}
			name := s.Key
			if s.Namespace != "" {
				name = s.Namespace + "." + name
			}
			f, ok := node.Fields[name]
			if !ok || !strings.HasSuffix(f.Type, "_reference") {
				continue
			}
			window := 0
			if f.IsList {
				window = defaultWindow
				if s.First > 0 {
					window = min(s.First, maxWindow)
				}
			}
			fieldKey := w.key + "\x00" + name
			for _, r := range b.refs[fieldKey] {
				wanted[r.kind] = append(wanted[r.kind], r.id)
			}
			steps = append(steps, step{fieldKey, window, w.path[1:]})
		}
		if b.fields > maxFields {
			return ErrBudget
		}
		if err := b.resolve(wanted); err != nil {
			return err
		}
		frontier = frontier[:0]
		for _, s := range steps {
			b.settle(s.field, s.window)
			if len(s.rest) == 0 {
				continue
			}
			key, name, _ := strings.Cut(s.field, "\x00")
			value := b.g.Nodes[key].Fields[name].Value
			targets, _ := value.([]interface{})
			if one, ok := value.(map[string]interface{}); ok {
				targets = []interface{}{one}
			}
			for _, t := range targets {
				if r, ok := themerefs.ParseRef(t); ok {
					frontier = append(frontier, walk{themerefs.ResourceKey(r.Kind, r.ID), s.rest})
				}
			}
		}
	}
	return nil
}

func (b *builder) visit(key string) error {
	if !b.plan[key] {
		b.plan[key] = true
		if len(b.plan) > maxVisited {
			return ErrBudget
		}
		b.fields += len(b.g.Nodes[key].Fields)
	}
	return nil
}

// current is the node of the route's own resource of kind, added when the page has one.
func (b *builder) current(page *data.PageData, kind string) (string, error) {
	switch {
	case kind == "product" && page.Product != nil:
		return themerefs.ResourceKey("product", page.Product.ID), nil
	case kind == "collection" && page.Collection != nil && page.Collection.ID != "":
		key := themerefs.ResourceKey("collection", page.Collection.ID)
		b.g.Nodes[key] = themerefs.DataNode{Kind: "collection", ID: page.Collection.ID, System: collectionSystem(*page.Collection), Fields: map[string]themerefs.DataField{}}
		return key, nil
	case kind == "page" && page.Page != nil:
		key := themerefs.ResourceKey("page", page.Page.ID)
		b.g.Nodes[key] = themerefs.DataNode{Kind: "page", ID: page.Page.ID, System: pageSystem(*page.Page), Fields: map[string]themerefs.DataField{}}
		return key, nil
	case kind == "article" && page.Article != nil:
		key := themerefs.ResourceKey("article", page.Article.ID)
		b.g.Nodes[key] = themerefs.DataNode{Kind: "article", ID: page.Article.ID, System: articleSystem(*page.Article), Fields: map[string]themerefs.DataField{}}
		return key, nil
	case kind == "metaobject" && page.Metaobject != nil:
		key := themerefs.ResourceKey("metaobject", page.Metaobject.ID)
		if _, ok := b.g.Nodes[key]; !ok {
			id, _ := strconv.ParseInt(page.Metaobject.ID, 10, 64)
			if err := b.resolve(map[string][]int64{"metaobject": {id}}); err != nil {
				return "", err
			}
		}
		if _, ok := b.g.Nodes[key]; ok {
			return key, nil
		}
	}
	return "", nil
}

// decode types one stored value by its definition. A value that does not match its definition
// (written before a definition change, or by hand) is left out rather than guessed. A reference
// field's value is settled once its targets are known; its stored targets are returned.
func decode(r NativeField) (themerefs.DataField, []ref, bool) {
	f := themerefs.DataField{Type: r.Type, IsList: r.List}
	if kind, ok := strings.CutSuffix(r.Type, "_reference"); ok {
		var raws []json.RawMessage
		if r.List {
			if json.Unmarshal(r.Value, &raws) != nil {
				return f, nil, false
			}
		} else {
			raws = []json.RawMessage{r.Value}
		}
		refs := make([]ref, 0, len(raws))
		for _, raw := range raws {
			var stored struct {
				Kind string `json:"kind"`
				ID   string `json:"id"`
			}
			if json.Unmarshal(raw, &stored) != nil || stored.Kind != kind {
				return f, nil, false
			}
			id, err := strconv.ParseInt(stored.ID, 10, 64)
			if err != nil || id < 1 {
				return f, nil, false
			}
			refs = append(refs, ref{kind, id})
		}
		if len(refs) == 0 && !r.List {
			return f, nil, false
		}
		return f, refs, true
	}
	if r.List {
		var items []json.RawMessage
		if json.Unmarshal(r.Value, &items) != nil {
			return f, nil, false
		}
		list := make([]interface{}, 0, len(items))
		for _, item := range items {
			v, ok := scalar(r.Type, item)
			if !ok {
				return f, nil, false
			}
			list = append(list, v)
		}
		f.Value = list
		return f, nil, true
	}
	v, ok := scalar(r.Type, r.Value)
	f.Value = v
	return f, nil, ok
}

// scalar is the Liquid value of one stored scalar: numbers compare and calculate, booleans test, and
// dates stay ISO strings the date filter reads.
func scalar(typ string, raw json.RawMessage) (interface{}, bool) {
	switch typ {
	case "json", "rich_text_field", "money", "rating", "link", "antenna_gain", "area", "battery_charge_capacity", "battery_energy_capacity", "capacitance", "concentration", "data_storage_capacity", "data_transfer_rate", "dimension", "display_density", "distance", "duration", "electric_current", "electrical_resistance", "energy", "frequency", "illuminance", "inductance", "luminous_flux", "mass_flow_rate", "power", "pressure", "resolution", "rotational_speed", "sound_level", "speed", "temperature", "thermal_power", "voltage", "volume", "volumetric_flow_rate", "weight":
		var v any
		err := json.Unmarshal(raw, &v)
		return v, err == nil
	}
	var b bool
	if typ == "boolean" && json.Unmarshal(raw, &b) == nil {
		return b, true
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil, false
	}
	switch typ {
	case "single_line_text_field", "multi_line_text_field", "language", "date_time", "color", "url":
		return s, true
	case "number_integer":
		n, err := strconv.ParseInt(s, 10, 64)
		return n, err == nil
	case "number_decimal":
		n, err := strconv.ParseFloat(s, 64)
		return n, err == nil
	case "boolean":
		b, err := strconv.ParseBool(s)
		return b, err == nil && (s == "true" || s == "false")
	case "date":
		_, err := time.Parse(time.DateOnly, s)
		return s, err == nil
	}
	return nil, false
}

// The system of a native node carries its resource: the card a reference target reads as
// (.title, .url) and that product_list and image settings bind.

func image(img *data.Image) interface{} {
	if img == nil || img.Src == "" {
		return nil
	}
	return map[string]interface{}{"id": img.ID, "src": img.Src, "alt": img.Alt, "width": img.Width, "height": img.Height}
}

func money(v *int64) interface{} {
	if v == nil {
		return nil
	}
	return *v
}

func productCard(p data.Product) map[string]interface{} {
	var featured *data.Image
	if len(p.Images) > 0 {
		featured = &p.Images[0]
	}
	return map[string]interface{}{"id": p.ID, "handle": p.Slug, "title": p.Title, "url": p.URL, "vendor": p.Vendor, "type": p.ProductType,
		"price": p.PriceMin, "price_min": p.PriceMin, "price_max": p.PriceMax, "compare_at_price": money(p.CompareAtMin),
		"available": p.InStock, "featured_image": image(featured)}
}

func productSystem(p data.Product) map[string]interface{} {
	return map[string]interface{}{"id": p.ID, "handle": p.Slug, "title": p.Title, "url": p.URL, "resource": productCard(p)}
}

func variantSystem(v data.Variant, p data.Product) map[string]interface{} {
	link := p.URL + "?variant=" + url.QueryEscape(v.ID)
	options := make([]interface{}, 0, len(v.Options))
	for _, o := range v.Options {
		options = append(options, o)
	}
	return map[string]interface{}{"id": v.ID, "title": v.Title, "url": link, "resource": map[string]interface{}{
		"id": v.ID, "title": v.Title, "sku": v.SKU, "price": v.Price, "compare_at_price": money(v.CompareAtPrice), "available": v.InStock,
		"options": options, "image": image(v.Image), "url": link, "product": productCard(p)}}
}

func pageSystem(p data.Page) map[string]interface{} {
	return map[string]interface{}{"id": p.ID, "handle": p.Slug, "title": p.Title, "url": p.URL,
		"resource": map[string]interface{}{"id": p.ID, "handle": p.Slug, "title": p.Title, "url": p.URL}}
}

func articleSystem(a data.Article) map[string]interface{} {
	return map[string]interface{}{"id": a.ID, "handle": a.Slug, "title": a.Title, "url": a.URL, "resource": map[string]interface{}{
		"id": a.ID, "handle": a.Slug, "title": a.Title, "url": a.URL, "excerpt": a.Excerpt, "published_at": a.PublishedAt, "author": a.Author, "image": image(a.Image)}}
}

func collectionSystem(c data.Collection) map[string]interface{} {
	return map[string]interface{}{"id": c.ID, "handle": c.Slug, "title": c.Title, "url": c.URL,
		"resource": map[string]interface{}{"id": c.ID, "handle": c.Slug, "title": c.Title, "url": c.URL, "image": image(c.Image)}}
}

// MetaobjectFieldType is a public field of a public definition.
type MetaobjectFieldType struct {
	Type      string
	Key       string
	ValueType string
	List      bool
}

// PublicMetaobject assembles a public entry from its public text values (key → text), the visible
// targets of its public reference fields (key → ids in stored order) and its definition's public
// fields. A field the definition does not make public is left out.
func PublicMetaobject(id int64, typ, handle, url string, texts, edges json.RawMessage, defs []MetaobjectFieldType) (Metaobject, error) {
	m := Metaobject{ID: id, Type: typ, Handle: handle, URL: url}
	var values map[string]string
	if len(texts) > 0 {
		if err := json.Unmarshal(texts, &values); err != nil {
			return m, err
		}
	}
	var targets map[string][]int64
	if len(edges) > 0 {
		if err := json.Unmarshal(edges, &targets); err != nil {
			return m, err
		}
	}
	for _, d := range defs {
		if d.Type != typ {
			continue
		}
		if strings.HasSuffix(d.ValueType, "_reference") {
			m.Fields = append(m.Fields, MetaobjectField{Key: d.Key, Type: d.ValueType, List: d.List, Targets: targets[d.Key]})
		} else if text, ok := values[d.Key]; ok {
			m.Fields = append(m.Fields, MetaobjectField{Key: d.Key, Type: d.ValueType, List: d.List, Text: text})
		}
	}
	slices.SortFunc(m.Fields, func(a, b MetaobjectField) int { return strings.Compare(a.Key, b.Key) })
	return m, nil
}
