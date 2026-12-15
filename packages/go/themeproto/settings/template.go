// Package settings reads theme configuration and JSON templates:
// templates/*.json → sections → layout, with the settings_data.json chain.
// The template/section/block JSON structure matches Shopify's exactly, so a
// templates/page.*.json produced here uploads to a real theme unchanged.
package settings

import (
	"encoding/json"
	"fmt"

	"tabcommerce.io/themeproto"
)

// Template mirrors Shopify's OS 2.0 JSON template format
// (templates/page.*.json). Layout is "theme" by default, a custom layout
// name, or false to render sections without a layout.
type Template struct {
	Layout   json.RawMessage    `json:"layout,omitempty"`
	Wrapper  string             `json:"wrapper,omitempty"`
	Sections map[string]Section `json:"sections"`
	Order    []string           `json:"order"`
}

// Section mirrors one entry of a JSON template's "sections" map.
type Section struct {
	Type       string                 `json:"type"`
	Disabled   bool                   `json:"disabled,omitempty"`
	Settings   map[string]interface{} `json:"settings,omitempty"`
	Blocks     map[string]Block       `json:"blocks,omitempty"`
	BlockOrder []string               `json:"block_order,omitempty"`
	// CustomCSS is the merchant's CSS for this section (a list of strings,
	// see JoinCustomCSS); kept raw so a malformed value is a validation
	// issue on this section, not a parse error for the whole file.
	CustomCSS json.RawMessage `json:"custom_css,omitempty"`
}

// Block mirrors one entry of a section's "blocks" map.
type Block struct {
	Static     bool                   `json:"static,omitempty"`
	Blocks     map[string]Block       `json:"blocks,omitempty"`
	BlockOrder []string               `json:"block_order,omitempty"`
	Type       string                 `json:"type"`
	Disabled   bool                   `json:"disabled,omitempty"`
	Settings   map[string]interface{} `json:"settings,omitempty"`
}

func ParseTemplate(data []byte) (*Template, error) {
	var t Template
	if err := json.Unmarshal(themeproto.StripJSONComments(data), &t); err != nil {
		return nil, fmt.Errorf("theme: parse template JSON: %w", err)
	}
	// Shopify can render a route whose visible chrome is supplied entirely by
	// layout section groups (for example a Header-only acceptance page). Keep
	// rejecting a non-empty section map with no order, but allow the canonical
	// empty route template: {"sections": {}, "order": []}.
	if len(t.Order) == 0 && len(t.Sections) > 0 {
		return nil, fmt.Errorf("theme: template has no section order")
	}
	for _, id := range t.Order {
		if _, ok := t.Sections[id]; !ok {
			return nil, fmt.Errorf("theme: order references unknown section %q", id)
		}
	}
	return &t, nil
}

// LayoutName resolves the template's layout field: default "theme",
// a custom name, or "" when layout is false.
func (t *Template) LayoutName() (string, error) {
	if len(t.Layout) == 0 {
		return "theme", nil
	}
	var name string
	if err := json.Unmarshal(t.Layout, &name); err == nil {
		return name, nil
	}
	var disabled bool
	if err := json.Unmarshal(t.Layout, &disabled); err == nil && !disabled {
		return "", nil
	}
	return "", fmt.Errorf("theme: invalid layout value %s", string(t.Layout))
}
