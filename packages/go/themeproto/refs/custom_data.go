package refs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
)

// DataPath is finite: every reference hop is declared before the origin call.
type DataStep struct {
	Namespace string `json:"namespace,omitempty"`
	Key       string `json:"key"`
	OnType    string `json:"on_type,omitempty"`
	First     int    `json:"first,omitempty"`
	After     string `json:"after,omitempty"`
}
type DataSelection struct {
	Root Ref        `json:"root"`
	Path []DataStep `json:"path"`
}
type DataPlan struct {
	Version    int             `json:"version"`
	Selections []DataSelection `json:"selections"`
}
type DataBinding struct {
	Kind     string      `json:"kind"`
	Version  int         `json:"version"`
	Root     Ref         `json:"root"`
	Path     []DataStep  `json:"path"`
	Fallback interface{} `json:"fallback,omitempty"`
}

var dataIdentifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
var dataID = regexp.MustCompile(`^[1-9][0-9]*$`)

func IsDataBinding(v interface{}) bool {
	m, ok := v.(map[string]interface{})
	return ok && m["kind"] == "custom_data"
}
func ParseDataBinding(v interface{}) (DataBinding, error) {
	var b DataBinding
	raw, err := json.Marshal(v)
	if err != nil {
		return b, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&b); err != nil {
		return b, fmt.Errorf("invalid dynamic source: %w", err)
	}
	if b.Kind != "custom_data" || b.Version != 1 {
		return b, fmt.Errorf("unsupported dynamic source version")
	}
	if b.Root.ID == ListedID {
		// A setting resolves to one value; "listed" only applies to template declarations.
		return b, fmt.Errorf("invalid source identity")
	}
	return b, ValidateDataSelection(DataSelection{b.Root, b.Path})
}

// ListedID selects the custom data of every product summary listed on the page
// (collection and search results, related products, product resources).
const ListedID = "listed"

func ValidateDataSelection(s DataSelection) error {
	switch s.Root.Kind {
	case "product", "collection", "page", "article":
		if s.Root.ID != "current" && !(s.Root.Kind == "product" && s.Root.ID == ListedID) && !dataID.MatchString(s.Root.ID) {
			return fmt.Errorf("invalid source identity")
		}
	case "shop":
		if s.Root.ID != "0" {
			return fmt.Errorf("shop identity must be 0")
		}
	case "metaobject":
		if s.Root.ID != "current" && !dataID.MatchString(s.Root.ID) {
			return fmt.Errorf("invalid entry identity")
		}
	default:
		return fmt.Errorf("source kind is not public")
	}
	if s.Root.Kind != "metaobject" && s.Root.ID != "current" && s.Root.ID != ListedID {
		if _, err := strconv.ParseUint(s.Root.ID, 10, 63); err != nil {
			return fmt.Errorf("source identity out of range")
		}
	}
	if len(s.Path) < 1 || len(s.Path) > 6 {
		return fmt.Errorf("source path requires 1–6 fields")
	}
	for i, p := range s.Path {
		if !dataIdentifier.MatchString(p.Key) || p.Namespace != "" && !dataIdentifier.MatchString(p.Namespace) || p.OnType != "" && !dataIdentifier.MatchString(p.OnType) {
			return fmt.Errorf("invalid source field")
		}
		if i == 0 && s.Root.Kind != "metaobject" && p.Namespace == "" {
			return fmt.Errorf("native source requires a namespace")
		}
		if p.First < 0 || p.First > 50 || len(p.After) > 2048 {
			return fmt.Errorf("invalid list window")
		}
	}
	return nil
}
func DataSettingCompatible(settingType, fieldType string, list bool) bool {
	if list {
		return settingType == "product_list" && fieldType == "product_reference" || settingType == "collection_list" && fieldType == "collection_reference"
	}
	switch settingType {
	case "text", "textarea":
		return fieldType == "single_line_text_field" || fieldType == "multi_line_text_field" || fieldType == "id"
	case "richtext":
		return fieldType == "rich_text_field" || fieldType == "single_line_text_field" || fieldType == "multi_line_text_field"
	case "inline_richtext":
		return fieldType == "single_line_text_field"
	case "checkbox":
		return fieldType == "boolean"
	case "number":
		return fieldType == "number_integer" || fieldType == "number_decimal"
	case "url":
		return fieldType == "url"
	case "image_picker":
		return fieldType == "file_reference"
	}
	return false
}
