package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"sync"

	"tabcommerce.io/themeproto"
)

// Market overrides follow Shopify's theme files (packages/contracts/theme-market-overrides.md):
// config/markets.json lists the customized markets and their parents, and
// <template>.context.<market>.json, <group>.context.<market>.json and
// config/settings_data.context.<market>.json hold one market's overrides of
// the file they name.

// MarketsPath lists the markets a theme is customized for.
const MarketsPath = "config/markets.json"

// MarketDefaultParent is Store default in config/markets.json.
const MarketDefaultParent = "@default"

const settingsDataPath = "config/settings_data.json"

var (
	marketHandle        = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	contextDocumentName = regexp.MustCompile(`^(.+)\.context\.([a-z][a-z0-9-]{0,31})\.json$`)
	contextSettingsName = regexp.MustCompile(`^settings_data\.context\.([a-z][a-z0-9-]{0,31})\.json$`)
	// maxMarketChain bounds a chain walk; markets.json is validated acyclic.
	maxMarketChain = 32
)

// ValidMarketHandle reports whether s is a market id usable in market files.
func ValidMarketHandle(s string) bool { return marketHandle.MatchString(s) }

// ParseMarketContextPath splits a market context file path into the file it
// overrides and the market: templates/index.context.ca.json is
// (templates/index.json, ca).
func ParseMarketContextPath(p string) (base, market string, ok bool) {
	dir, name := path.Split(p)
	switch dir {
	case "templates/", "sections/":
		m := contextDocumentName.FindStringSubmatch(name)
		if m == nil {
			return "", "", false
		}
		return dir + m[1] + ".json", m[2], true
	case "config/":
		m := contextSettingsName.FindStringSubmatch(name)
		if m == nil {
			return "", "", false
		}
		return settingsDataPath, m[1], true
	}
	return "", "", false
}

// MarketContextPath is the context file of market for a base document.
func MarketContextPath(base, market string) string {
	return strings.TrimSuffix(base, ".json") + ".context." + market + ".json"
}

// IsMarketFile reports whether p is config/markets.json or a market context
// file: theme files that are never templates, section groups or translation
// items themselves.
func IsMarketFile(p string) bool {
	if p == MarketsPath {
		return true
	}
	_, _, ok := ParseMarketContextPath(p)
	return ok
}

// marketMergeable reports whether p is a document market files can override.
func marketMergeable(p string) bool {
	if p == settingsDataPath {
		return true
	}
	dir, name := path.Split(p)
	return (dir == "templates/" || dir == "sections/") && strings.HasSuffix(name, ".json") && !IsMarketFile(p)
}

// ParseMarkets reads config/markets.json: market handle → parent.
func ParseMarkets(body []byte) (map[string]string, error) {
	doc, err := decodeObject(themeproto.StripJSONComments(body))
	if err != nil {
		return nil, fmt.Errorf("config/markets.json must be a JSON object")
	}
	for _, k := range doc.keys {
		if k != "markets" {
			return nil, fmt.Errorf("config/markets.json has unknown key %q", k)
		}
	}
	raw, _ := doc.get("markets")
	markets, err := decodeObject(raw)
	if err != nil {
		return nil, fmt.Errorf("config/markets.json needs a markets object")
	}
	out := make(map[string]string, len(markets.keys))
	for _, handle := range markets.keys {
		if !ValidMarketHandle(handle) {
			return nil, fmt.Errorf("market handle %q must be lowercase letters, digits and hyphens", handle)
		}
		entry, err := decodeObject(markets.vals[handle])
		if err != nil {
			return nil, fmt.Errorf("market %q must be an object with a parent", handle)
		}
		var parent string
		for _, k := range entry.keys {
			if k != "parent" {
				return nil, fmt.Errorf("market %q has unknown key %q", handle, k)
			}
		}
		raw, ok := entry.get("parent")
		if !ok || json.Unmarshal(raw, &parent) != nil {
			return nil, fmt.Errorf("market %q needs a parent", handle)
		}
		if parent != MarketDefaultParent && (!ValidMarketHandle(parent) || parent == handle) {
			return nil, fmt.Errorf("market %q parent must be @default or another market handle", handle)
		}
		out[handle] = parent
	}
	for handle := range out {
		seen := map[string]bool{}
		for node := handle; node != MarketDefaultParent; {
			if seen[node] {
				return nil, fmt.Errorf("market %q inherits from itself through its parents", handle)
			}
			seen[node] = true
			parent, ok := out[node]
			if !ok {
				break
			}
			node = parent
		}
	}
	return out, nil
}

// MarketChain lists the markets whose context files apply to market,
// farthest ancestor first. A market listed in markets.json continues at its
// parent there; an unlisted one continues at parentOf (the market
// directory's storefront parent, "" for Store default). parentOf may be nil.
func MarketChain(listed map[string]string, market string, parentOf func(string) string) []string {
	var chain []string
	seen := map[string]bool{}
	for node := market; node != "" && node != MarketDefaultParent && !seen[node] && len(seen) < maxMarketChain; {
		seen[node] = true
		if parent, ok := listed[node]; ok {
			chain = append(chain, node)
			node = parent
			continue
		}
		if parentOf == nil {
			break
		}
		node = parentOf(node)
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

// ReadMarketChain resolves market's chain from the theme's markets.json. A
// theme without one, or with an invalid one (never saved: validation), has
// no market overrides.
func ReadMarketChain(ctx context.Context, reader themeproto.Reader, market string, parentOf func(string) string) []string {
	if market == "" {
		return nil
	}
	body, err := reader.GetThemeFile(ctx, MarketsPath)
	if err != nil {
		return nil
	}
	listed, err := ParseMarkets(body)
	if err != nil {
		return nil
	}
	return MarketChain(listed, market, parentOf)
}

// MergeMarketTemplate applies context layers (farthest ancestor first) to a
// JSON template or section group.
func MergeMarketTemplate(base []byte, layers ...[]byte) ([]byte, error) {
	out, _, err := mergeMarketTemplate(base, layers)
	return out, err
}

// MergeMarketSettings applies settings_data context layers to settings_data.json.
func MergeMarketSettings(base []byte, layers ...[]byte) ([]byte, error) {
	return mergeMarketSettings(base, layers)
}

// marketOverrides are the text keys a merge replaced: translations of the
// base value do not apply to them.
type marketOverrides struct {
	settings map[string]bool // section id \x00 block key \x00 setting
	added    map[string]bool // sections added by a market
}

func (o *marketOverrides) setting(section, block, setting string) {
	o.settings[section+"\x00"+block+"\x00"+setting] = true
}

func mergeMarketTemplate(base []byte, layers [][]byte) ([]byte, *marketOverrides, error) {
	overrides := &marketOverrides{settings: map[string]bool{}, added: map[string]bool{}}
	doc, err := decodeObject(themeproto.StripJSONComments(base))
	if err != nil {
		return nil, nil, fmt.Errorf("theme: parse template JSON: %w", err)
	}
	sections := objectAt(doc, "sections")
	order := stringsAt(doc, "order")
	for _, body := range layers {
		layer, err := decodeObject(themeproto.StripJSONComments(body))
		if err != nil {
			return nil, nil, fmt.Errorf("theme: parse market context: %w", err)
		}
		entries := objectAt(layer, "sections")
		var added []string
		for _, id := range entries.keys {
			entry, err := decodeObject(entries.vals[id])
			if err != nil {
				return nil, nil, fmt.Errorf("theme: market section %q must be an object", id)
			}
			if current, ok := sections.get(id); ok {
				merged, err := mergeEntry(current, entry, overrides, id, "")
				if err != nil {
					return nil, nil, err
				}
				sections.set(id, merged)
			} else if hasType(entry) {
				sections.set(id, entries.vals[id])
				overrides.added[id] = true
				added = append(added, id)
			}
		}
		if raw, ok := layer.get("order"); ok {
			var custom []string
			if err := json.Unmarshal(raw, &custom); err != nil {
				return nil, nil, fmt.Errorf("theme: market order must list section ids")
			}
			order = existing(custom, sections)
			keep := map[string]bool{}
			for _, id := range order {
				keep[id] = true
			}
			for _, id := range append([]string(nil), sections.keys...) {
				if !keep[id] {
					sections.del(id)
				}
			}
		} else {
			order = appendMissing(order, added)
		}
	}
	doc.set("sections", mustJSON(sections))
	doc.set("order", mustJSON(order))
	return mustJSON(doc), overrides, nil
}

// mergeEntry merges one context entry into a section, block or app embed.
// key is the entry's translation key: "" for a section, BlockKey for a block.
func mergeEntry(current json.RawMessage, entry *rawObject, overrides *marketOverrides, section, key string) (json.RawMessage, error) {
	out, err := decodeObject(current)
	if err != nil {
		return nil, fmt.Errorf("theme: section %q must be an object", section)
	}
	var addedBlocks []string
	for _, k := range entry.keys {
		v := entry.vals[k]
		switch k {
		case "settings":
			with, err := decodeObject(v)
			if err != nil {
				return nil, fmt.Errorf("theme: market settings of %q must be an object", section)
			}
			settings := objectAt(out, "settings")
			for _, id := range with.keys {
				settings.set(id, with.vals[id])
				if overrides != nil {
					overrides.setting(section, key, id)
				}
			}
			out.set("settings", mustJSON(settings))
		case "disabled", "custom_css":
			out.set(k, v)
		case "blocks":
			with, err := decodeObject(v)
			if err != nil {
				return nil, fmt.Errorf("theme: market blocks of %q must be an object", section)
			}
			blocks := objectAt(out, "blocks")
			for _, id := range with.keys {
				child, err := decodeObject(with.vals[id])
				if err != nil {
					return nil, fmt.Errorf("theme: market block %q must be an object", id)
				}
				if existingBlock, ok := blocks.get(id); ok {
					merged, err := mergeEntry(existingBlock, child, overrides, section, BlockKey(key, id, isStatic(existingBlock)))
					if err != nil {
						return nil, err
					}
					blocks.set(id, merged)
				} else if hasType(child) {
					blocks.set(id, with.vals[id])
					if !isStatic(with.vals[id]) {
						addedBlocks = append(addedBlocks, id)
					}
				}
			}
			out.set("blocks", mustJSON(blocks))
		}
	}
	blocks := objectAt(out, "blocks")
	if raw, ok := entry.get("block_order"); ok {
		var custom []string
		if err := json.Unmarshal(raw, &custom); err != nil {
			return nil, fmt.Errorf("theme: market block_order of %q must list block ids", section)
		}
		order := existing(custom, blocks)
		keep := map[string]bool{}
		for _, id := range order {
			keep[id] = true
		}
		for _, id := range append([]string(nil), blocks.keys...) {
			if !keep[id] && !isStatic(blocks.vals[id]) {
				blocks.del(id)
			}
		}
		if len(blocks.keys) > 0 || out.has("blocks") {
			out.set("blocks", mustJSON(blocks))
		}
		out.set("block_order", mustJSON(order))
	} else if len(addedBlocks) > 0 {
		out.set("block_order", mustJSON(appendMissing(stringsAt(out, "block_order"), addedBlocks)))
	}
	return mustJSON(out), nil
}

func mergeMarketSettings(base []byte, layers [][]byte) ([]byte, error) {
	if len(bytes.TrimSpace(base)) == 0 {
		base = []byte(`{}`)
	}
	doc, err := decodeObject(themeproto.StripJSONComments(base))
	if err != nil {
		return nil, fmt.Errorf("theme: parse settings_data.json: %w", err)
	}
	current := &rawObject{vals: map[string]json.RawMessage{}}
	if raw, ok := doc.get("current"); ok {
		var name string
		if json.Unmarshal(raw, &name) == nil {
			presets := objectAt(doc, "presets")
			preset, ok := presets.get(name)
			if !ok {
				return nil, fmt.Errorf("theme: settings preset %q not found", name)
			}
			raw = preset
		}
		if current, err = decodeObject(raw); err != nil {
			return nil, fmt.Errorf("theme: unrecognized settings_data.json current value")
		}
	}
	for _, body := range layers {
		layer, err := decodeObject(themeproto.StripJSONComments(body))
		if err != nil {
			return nil, fmt.Errorf("theme: parse market settings context: %w", err)
		}
		with := objectAt(layer, "current")
		for _, k := range with.keys {
			if k != "blocks" {
				current.set(k, with.vals[k])
				continue
			}
			embeds, err := decodeObject(with.vals[k])
			if err != nil {
				return nil, fmt.Errorf("theme: market app embeds must be an object")
			}
			blocks := objectAt(current, "blocks")
			for _, id := range embeds.keys {
				entry, err := decodeObject(embeds.vals[id])
				if err != nil {
					return nil, fmt.Errorf("theme: market app embed %q must be an object", id)
				}
				if existingEmbed, ok := blocks.get(id); ok {
					merged, err := mergeEntry(existingEmbed, entry, nil, "", "")
					if err != nil {
						return nil, err
					}
					blocks.set(id, merged)
				} else if hasType(entry) {
					blocks.set(id, embeds.vals[id])
				}
			}
			current.set("blocks", mustJSON(blocks))
		}
		if css, ok := layer.get("custom_css"); ok {
			doc.set("custom_css", css)
		}
	}
	doc.set("current", mustJSON(current))
	return mustJSON(doc), nil
}

// MarketReader serves a theme as market chain sees it: JSON templates,
// section groups and settings_data.json merged with the chain's context
// files, the market files themselves hidden, and translations of overridden
// text dropped. An empty chain is Store default: reader itself.
func MarketReader(reader themeproto.Reader, chain []string) themeproto.Reader {
	if len(chain) == 0 {
		return reader
	}
	return &MarketReaderVersion{base: reader, chain: append([]string(nil), chain...), merged: map[string]mergedFile{}}
}

type mergedFile struct {
	body      []byte
	overrides *marketOverrides
	err       error
}

type MarketReaderVersion struct {
	base   themeproto.Reader
	chain  []string
	mu     sync.Mutex
	merged map[string]mergedFile
}

// Memo keeps a value on the theme under this market chain: the view is the theme's files and the
// chain, nothing else.
func (r *MarketReaderVersion) Memo(key string, compute func() (any, error)) (any, error) {
	if m, ok := r.base.(themeproto.Memoizer); ok {
		return m.Memo("market\x00"+strings.Join(r.chain, "\x00")+"\x01"+key, compute)
	}
	return compute()
}

func (r *MarketReaderVersion) AssetURL(ctx context.Context, p string) string {
	return r.base.AssetURL(ctx, p)
}
func (r *MarketReaderVersion) FileURL(ctx context.Context, p string) string {
	return r.base.FileURL(ctx, p)
}
func (r *MarketReaderVersion) GetIcon(ctx context.Context, name string) (string, error) {
	return r.base.GetIcon(ctx, name)
}

func (r *MarketReaderVersion) ThemeFileExists(ctx context.Context, p string) (bool, error) {
	if IsMarketFile(p) {
		return false, nil
	}
	return r.base.ThemeFileExists(ctx, p)
}

func (r *MarketReaderVersion) ListFiles(ctx context.Context, prefix string) ([]string, error) {
	files, err := r.base.ListFiles(ctx, prefix)
	if err != nil {
		return nil, err
	}
	out := files[:0:0]
	for _, f := range files {
		if !IsMarketFile(f) {
			out = append(out, f)
		}
	}
	return out, nil
}

func (r *MarketReaderVersion) GetThemeFile(ctx context.Context, p string) ([]byte, error) {
	if IsMarketFile(p) {
		return nil, themeproto.ErrThemeFileNotFound
	}
	if marketMergeable(p) {
		f := r.merge(ctx, p)
		return f.body, f.err
	}
	if strings.HasPrefix(p, "config/") && ContentFileName.MatchString(strings.TrimPrefix(p, "config/")) {
		return r.content(ctx, p)
	}
	return r.base.GetThemeFile(ctx, p)
}

func (r *MarketReaderVersion) merge(ctx context.Context, p string) mergedFile {
	r.mu.Lock()
	if f, ok := r.merged[p]; ok {
		r.mu.Unlock()
		return f
	}
	r.mu.Unlock()
	f := r.compute(ctx, p)
	r.mu.Lock()
	r.merged[p] = f
	r.mu.Unlock()
	return f
}

func (r *MarketReaderVersion) compute(ctx context.Context, p string) mergedFile {
	base, err := r.base.GetThemeFile(ctx, p)
	missing := errors.Is(err, themeproto.ErrThemeFileNotFound)
	if err != nil && !missing {
		return mergedFile{err: err}
	}
	var layers [][]byte
	for _, market := range r.chain {
		body, err := r.base.GetThemeFile(ctx, MarketContextPath(p, market))
		if errors.Is(err, themeproto.ErrThemeFileNotFound) {
			continue
		}
		if err != nil {
			return mergedFile{err: err}
		}
		layers = append(layers, body)
	}
	if len(layers) == 0 || (missing && p != settingsDataPath) {
		return mergedFile{body: base, err: err}
	}
	if p == settingsDataPath {
		body, err := mergeMarketSettings(base, layers)
		return mergedFile{body: body, err: err}
	}
	body, overrides, err := mergeMarketTemplate(base, layers)
	return mergedFile{body: body, overrides: overrides, err: err}
}

// content drops translations of text the chain overrides: an override shows
// its own value in every language (packages/contracts/theme-market-overrides.md).
func (r *MarketReaderVersion) content(ctx context.Context, p string) ([]byte, error) {
	body, err := r.base.GetThemeFile(ctx, p)
	if err != nil {
		return nil, err
	}
	translations, err := ParseContentTranslations(body)
	if err != nil {
		return body, nil // invalid files fail validation; render as stored
	}
	changed := false
	for file, sections := range translations {
		if !marketMergeable(file) || r.contextless(ctx, file) {
			continue
		}
		f := r.merge(ctx, file)
		if f.err != nil || f.overrides == nil {
			continue
		}
		for id, tr := range sections {
			if f.overrides.added[id] {
				delete(sections, id)
				changed = true
				continue
			}
			for setting := range tr.Settings {
				if f.overrides.settings[id+"\x00\x00"+setting] {
					delete(tr.Settings, setting)
					if tr.SourceDigests != nil {
						delete(tr.SourceDigests.Settings, setting)
					}
					changed = true
				}
			}
			for block, values := range tr.Blocks {
				for setting := range values {
					if f.overrides.settings[id+"\x00"+block+"\x00"+setting] {
						delete(values, setting)
						if tr.SourceDigests != nil && tr.SourceDigests.Blocks[block] != nil {
							delete(tr.SourceDigests.Blocks[block], setting)
						}
						changed = true
					}
				}
			}
			sections[id] = tr
		}
	}
	if !changed {
		return body, nil
	}
	return json.Marshal(translations)
}

// contextless reports whether no market of the chain overrides file.
func (r *MarketReaderVersion) contextless(ctx context.Context, file string) bool {
	for _, market := range r.chain {
		if ok, err := r.base.ThemeFileExists(ctx, MarketContextPath(file, market)); err == nil && ok {
			return false
		}
	}
	return true
}

// rawObject is a JSON object that keeps its key order and raw values, so a
// merge copies values (color scheme order, number formatting) unchanged.
type rawObject struct {
	keys []string
	vals map[string]json.RawMessage
}

func decodeObject(raw []byte) (*rawObject, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, fmt.Errorf("not a JSON object")
	}
	o := &rawObject{vals: map[string]json.RawMessage{}}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := tok.(string)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		o.set(key, value)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("trailing data after JSON object")
	}
	return o, nil
}

func (o *rawObject) has(k string) bool { _, ok := o.vals[k]; return ok }

func (o *rawObject) get(k string) (json.RawMessage, bool) {
	v, ok := o.vals[k]
	return v, ok
}

func (o *rawObject) set(k string, v json.RawMessage) {
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = append(json.RawMessage(nil), v...)
}

func (o *rawObject) del(k string) {
	if _, ok := o.vals[k]; !ok {
		return
	}
	delete(o.vals, k)
	for i, key := range o.keys {
		if key == k {
			o.keys = append(o.keys[:i:i], o.keys[i+1:]...)
			break
		}
	}
}

func (o *rawObject) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		key, _ := json.Marshal(k)
		b.Write(key)
		b.WriteByte(':')
		var compact bytes.Buffer
		if err := json.Compact(&compact, o.vals[k]); err != nil {
			return nil, err
		}
		b.Write(compact.Bytes())
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// objectAt returns the object at k, or an empty one.
func objectAt(o *rawObject, k string) *rawObject {
	if raw, ok := o.get(k); ok {
		if child, err := decodeObject(raw); err == nil {
			return child
		}
	}
	return &rawObject{vals: map[string]json.RawMessage{}}
}

func stringsAt(o *rawObject, k string) []string {
	var out []string
	if raw, ok := o.get(k); ok {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func hasType(o *rawObject) bool {
	raw, ok := o.get("type")
	var t string
	return ok && json.Unmarshal(raw, &t) == nil && t != ""
}

func isStatic(raw json.RawMessage) bool {
	var b struct {
		Static bool `json:"static"`
	}
	return json.Unmarshal(raw, &b) == nil && b.Static
}

// existing keeps the ids present in o, each once, in the given order.
func existing(ids []string, o *rawObject) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, id := range ids {
		if o.has(id) && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func appendMissing(order, ids []string) []string {
	out := append([]string{}, order...)
	seen := map[string]bool{}
	for _, id := range out {
		seen[id] = true
	}
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func mustJSON(v interface{}) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // only raw messages already decoded as JSON reach here
	}
	return b
}
