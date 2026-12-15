package commerceread

import (
	"encoding/json"

	"tabcommerce.io/domain/storefront/data"
)

// ImageSrc is the picture of a concrete item: its variant's own image, else
// the product's first one ("" without one).
func ImageSrc(productImages, variantImage []byte) string {
	if src := decodeImage(variantImage).Src; src != "" {
		return src
	}
	var all []image
	if json.Unmarshal(productImages, &all) != nil {
		return ""
	}
	for _, i := range all {
		if i.Src != "" {
			return i.Src
		}
	}
	return ""
}

// Choice is one option a variant fixes ("Color": "Black").
type Choice struct{ Name, Value string }

// Choices names a variant's option values by the product's options
// (a list of {name, values} in position order).
func Choices(optionValuesJSON, optionsJSON []byte) []Choice {
	var named []struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(optionsJSON, &named) != nil {
		return nil
	}
	options := make([]data.Option, len(named))
	for i, o := range named {
		options[i] = data.Option{Name: o.Name}
	}
	values := optionValues(optionValuesJSON, options)
	var out []Choice
	for i, v := range values {
		if i < len(options) && v != "" {
			out = append(out, Choice{Name: options[i].Name, Value: v})
		}
	}
	return out
}
