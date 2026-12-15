package refs

import (
	"fmt"
)

// Ref is a stable resource reference saved in theme settings:
// {"kind": "product", "id": "123"}. The host resolves these before rendering.
type Ref = ResourceRef
type ResourceRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	// Full asks for the complete resource. A single product setting reads
	// like Shopify's product drop (variants, options, media); lists and
	// collections stay summaries.
	Full bool `json:"full,omitempty"`
}

// Resource kinds a setting can reference.
const (
	KindProduct    = "product"
	KindCollection = "collection"
	KindPage       = "page"
	KindMenu       = "menu"
	KindImage      = "image"
	KindBlog       = "blog"
)

// settingKinds maps schema setting types to the resource kind they hold.
// listSettings hold an array of refs; link_list is one menu despite its name.
var listSettings = map[string]bool{"product_list": true, "collection_list": true}

var settingKinds = map[string]string{
	"product":         KindProduct,
	"product_list":    KindProduct,
	"collection":      KindCollection,
	"collection_list": KindCollection,
	"page":            KindPage,
	"link_list":       KindMenu,
	"image_picker":    KindImage,
	"blog":            KindBlog,
}

// SettingKind returns the resource kind a setting type references, and
// whether the setting holds a list.
func SettingKind(settingType string) (kind string, list bool, ok bool) {
	kind, ok = settingKinds[settingType]
	return kind, listSettings[settingType], ok
}

// ResourcesBinding is the globals key holding resolved page data by
// ResourceKey(kind, id). The host fills it from page data.
const ResourcesBinding = "__resources"

func ResourceKey(kind, id string) string { return kind + ":" + id }

// ParseRef reads a {kind, id} setting value.
func ParseRef(v interface{}) (Ref, bool) {
	m, ok := v.(map[string]interface{})
	if !ok {
		return Ref{}, false
	}
	kind, _ := m["kind"].(string)
	var id string
	switch raw := m["id"].(type) {
	case string:
		id = raw
	case float64:
		if raw == float64(int64(raw)) {
			id = fmt.Sprintf("%d", int64(raw))
		}
	case int:
		id = fmt.Sprintf("%d", raw)
	}
	if kind == "" || id == "" {
		return Ref{}, false
	}
	return Ref{Kind: kind, ID: id}, true
}
