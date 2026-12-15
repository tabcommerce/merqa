package themeeditor

import (
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/settings"
)

// Setting is one input of a section, block or theme settings schema.
type Setting struct {
	Type        string   `json:"type"`
	ID          string   `json:"id,omitempty"`
	Label       string   `json:"label,omitempty"`
	Info        string   `json:"info,omitempty"`
	Default     any      `json:"default,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	Step        *float64 `json:"step,omitempty"`
	Unit        string   `json:"unit,omitempty"`
	Options     []Option `json:"options,omitempty"`
	// Content is the text of header and paragraph pseudo-settings.
	Content string `json:"content,omitempty"`
	// VisibleIf hides the input unless a Liquid condition over the settings
	// holds, e.g. "{{ section.settings.show_button }}".
	VisibleIf string `json:"visible_if,omitempty"`
	// Definition lists the inputs of each scheme in a color_scheme_group.
	Definition []Setting `json:"definition,omitempty"`
	// Role maps a color_scheme_group's style roles (background, text, ...)
	// to definition ids; passed through as the theme wrote it.
	Role map[string]any `json:"role,omitempty"`
}

type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type BlockSchema struct {
	AcceptsThemeBlocks bool                 `json:"accepts_theme_blocks,omitempty"`
	AcceptsAppBlocks   bool                 `json:"accepts_app_blocks,omitempty"`
	ThemeBlocks        []string             `json:"theme_blocks,omitempty"`
	Presets            []Preset             `json:"presets,omitempty"`
	StaticBlocks       []client.StaticBlock `json:"static_blocks,omitempty"`
	Type               string               `json:"type"`
	Name               string               `json:"name"`
	Limit              int                  `json:"limit,omitempty"`
	Settings           []Setting            `json:"settings"`
}

type PresetBlock struct {
	ID       string         `json:"id,omitempty"`
	Static   bool           `json:"static,omitempty"`
	Blocks   []PresetBlock  `json:"blocks,omitempty"`
	Type     string         `json:"type"`
	Settings map[string]any `json:"settings,omitempty"`
}

type Preset struct {
	Name string `json:"name"`
	// Category groups presets in the editor's section picker.
	Category string         `json:"category,omitempty"`
	Settings map[string]any `json:"settings,omitempty"`
	Blocks   []PresetBlock  `json:"blocks,omitempty"`
}

// Placement limits where a section may be added: template names
// ("product") and section group types ("header").
type Placement struct {
	Templates []string `json:"templates,omitempty"`
	Groups    []string `json:"groups,omitempty"`
}

type SectionSchema struct {
	Type      string        `json:"type"`
	Name      string        `json:"name"`
	Limit     int           `json:"limit,omitempty"`
	MaxBlocks int           `json:"max_blocks,omitempty"`
	Settings  []Setting     `json:"settings"`
	Blocks    []BlockSchema `json:"blocks"`
	// AcceptsThemeBlocks is set when the schema lists {"type": "@theme"}:
	// any theme block (blocks/*.liquid) can be added.
	AcceptsThemeBlocks bool `json:"accepts_theme_blocks"`
	// AcceptsAppBlocks is set when the schema lists {"type": "@app"}:
	// installed apps' Theme App Extension blocks can be added.
	AcceptsAppBlocks bool                 `json:"accepts_app_blocks"`
	ThemeBlocks      []string             `json:"theme_blocks,omitempty"`
	StaticBlocks     []client.StaticBlock `json:"static_blocks,omitempty"`
	Presets          []Preset             `json:"presets"`
	EnabledOn        *Placement           `json:"enabled_on,omitempty"`
	DisabledOn       *Placement           `json:"disabled_on,omitempty"`
}

type SettingsGroup struct {
	Name     string    `json:"name"`
	Settings []Setting `json:"settings"`
}

type rawSectionSchema struct {
	Name       string        `json:"name"`
	Limit      int           `json:"limit"`
	MaxBlocks  int           `json:"max_blocks"`
	Settings   []Setting     `json:"settings"`
	Blocks     []BlockSchema `json:"blocks"`
	Presets    []Preset      `json:"presets"`
	EnabledOn  *Placement    `json:"enabled_on"`
	DisabledOn *Placement    `json:"disabled_on"`
}

func sectionSchema(sectionType string, source client.Schema) (SectionSchema, bool) {
	var raw rawSectionSchema
	if json.Unmarshal(source.JSON, &raw) != nil {
		return SectionSchema{}, false
	}
	out := SectionSchema{
		Type: sectionType, Name: raw.Name, Limit: raw.Limit, MaxBlocks: raw.MaxBlocks, StaticBlocks: source.Static,
		Settings: orEmpty(raw.Settings), Blocks: []BlockSchema{}, Presets: raw.Presets,
		EnabledOn: raw.EnabledOn, DisabledOn: raw.DisabledOn,
	}
	if out.Presets == nil {
		out.Presets = []Preset{}
	}
	if out.Name == "" {
		out.Name = sectionType
	}
	for _, b := range raw.Blocks {
		switch {
		case b.Type == "@theme":
			out.AcceptsThemeBlocks = true
		case b.Type == "@app":
			out.AcceptsAppBlocks = true
		case strings.HasPrefix(b.Type, "@"):
		case b.Name == "":
			out.ThemeBlocks = append(out.ThemeBlocks, b.Type)
		default:
			b.Settings = orEmpty(b.Settings)
			out.Blocks = append(out.Blocks, b)
		}
	}
	return out, true
}

func blockSchema(blockType string, source client.Schema) (BlockSchema, bool) {
	section, ok := sectionSchema(blockType, source)
	if !ok {
		return BlockSchema{}, false
	}
	return BlockSchema{Type: blockType, Name: section.Name, Settings: section.Settings, Limit: section.Limit, AcceptsThemeBlocks: section.AcceptsThemeBlocks, AcceptsAppBlocks: section.AcceptsAppBlocks, ThemeBlocks: section.ThemeBlocks, Presets: section.Presets, StaticBlocks: section.StaticBlocks}, true
}

// Presets may use Shopify's ordered map or array form. The public editor API
// always emits arrays; only static ids need preserving on insertion.
func decodePresetBlocks(raw json.RawMessage, order []string) ([]PresetBlock, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	if raw[0] == '[' {
		var out []PresetBlock
		err := json.Unmarshal(raw, &out)
		return out, err
	}
	var blocks map[string]PresetBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil, err
	}
	var out []PresetBlock
	seen := map[string]bool{}
	for _, id := range order {
		b, ok := blocks[id]
		if !ok || seen[id] || b.Static {
			return nil, fmt.Errorf("invalid preset block_order")
		}
		seen[id] = true
		b.ID = id
		out = append(out, b)
	}
	for _, id := range sortedKeys(blocks) {
		if seen[id] {
			continue
		}
		b := blocks[id]
		if !b.Static {
			return nil, fmt.Errorf("preset dynamic block missing from block_order")
		}
		b.ID = id
		out = append(out, b)
	}
	return out, nil
}
func (p *Preset) UnmarshalJSON(body []byte) error {
	var raw struct {
		Name     string          `json:"name"`
		Category string          `json:"category"`
		Settings map[string]any  `json:"settings"`
		Blocks   json.RawMessage `json:"blocks"`
		Order    []string        `json:"block_order"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return err
	}
	blocks, err := decodePresetBlocks(raw.Blocks, raw.Order)
	if err != nil {
		return err
	}
	*p = Preset{Name: raw.Name, Category: raw.Category, Settings: raw.Settings, Blocks: blocks}
	return nil
}
func (p *PresetBlock) UnmarshalJSON(body []byte) error {
	var raw struct {
		ID       string          `json:"id"`
		Type     string          `json:"type"`
		Static   bool            `json:"static"`
		Settings map[string]any  `json:"settings"`
		Blocks   json.RawMessage `json:"blocks"`
		Order    []string        `json:"block_order"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return err
	}
	blocks, err := decodePresetBlocks(raw.Blocks, raw.Order)
	if err != nil {
		return err
	}
	*p = PresetBlock{ID: raw.ID, Type: raw.Type, Static: raw.Static, Settings: raw.Settings, Blocks: blocks}
	return nil
}

func settingsSchema(source []byte) ([]SettingsGroup, int) {
	var groups []json.RawMessage
	if json.Unmarshal(themeproto.StripJSONComments(source), &groups) != nil {
		return []SettingsGroup{}, 0
	}
	out := []SettingsGroup{}
	version := 0
	for _, raw := range groups {
		var group struct {
			Name            string    `json:"name"`
			Settings        []Setting `json:"settings"`
			ContractVersion int       `json:"theme_contract_version"`
		}
		if json.Unmarshal(raw, &group) != nil {
			continue
		}
		if group.Name == "theme_info" {
			version = group.ContractVersion
			continue
		}
		out = append(out, SettingsGroup{Name: group.Name, Settings: orEmpty(group.Settings)})
	}
	return out, version
}

func orEmpty(s []Setting) []Setting {
	if s == nil {
		return []Setting{}
	}
	return s
}

// fileKind classifies the documents the editor edits.
// Market context files are documents but never templates or groups.
func isTemplate(p string) bool {
	return strings.HasPrefix(p, "templates/") && path.Ext(p) == ".json" && !settings.IsMarketFile(p)
}

func isSectionGroup(p string) bool {
	return strings.HasPrefix(p, "sections/") && path.Ext(p) == ".json" && !settings.IsMarketFile(p)
}

// templateName maps "templates/product.json" to "product".
func templateName(p string) string {
	return strings.TrimSuffix(strings.TrimPrefix(p, "templates/"), ".json")
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
