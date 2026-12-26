package customdata

import (
	"bytes"
	"encoding/json"
	"maps"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/currency"
	"tabcommerce.io/themeproto/refs"
)

// Additional scalar types shared by all native owners, alongside single-line text.
var nativeScalarTypes = append([]string{
	"number_integer", "number_decimal", "boolean", "date", "date_time", "multi_line_text_field", "rich_text_field",
	"url", "link", "color", "money", "rating", "json", "language",
}, slices.Sorted(maps.Keys(measurementUnits))...)

func nativeScalarType(typ string, list bool) bool {
	if typ == "email" || typ == "choice_list" || typ == "id" {
		return !list
	}
	if typ != "single_line_text_field" && !slices.Contains(nativeScalarTypes, typ) {
		return false
	}
	switch typ {
	case "multi_line_text_field", "rich_text_field", "boolean", "money", "json", "language":
		return !list
	}
	return true
}

var hexRGB = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)
var localeCode = regexp.MustCompile(`^[a-z]{2,3}(_[A-Z]{2})?$`)

func normalizeNativeScalar(typ string, list bool, raw json.RawMessage) json.RawMessage {
	if list {
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil || items == nil || len(items) > 100 {
			return raw
		}
		for i, v := range items {
			items[i] = normalizeNativeScalar(typ, false, v)
		}
		result, _ := json.Marshal(items)
		return result
	}
	if typ != "color" && typ != "date_time" {
		return numberString(typ, raw)
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return raw
	}
	if typ == "date_time" {
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return raw
		}
		s = t.UTC().Format(time.RFC3339Nano)
	} else if hexRGB.MatchString(s) {
		s = strings.ToLower(s)
		if len(s) == 4 {
			s = "#" + strings.Repeat(s[1:2], 2) + strings.Repeat(s[2:3], 2) + strings.Repeat(s[3:], 2)
		}
	}
	result, _ := json.Marshal(s)
	return result
}

func structuredValue(typ string, raw json.RawMessage) bool {
	if len(raw) > 128<<10 || !uniqueKeys(raw) {
		return false
	}
	if typ == "json" {
		return true
	}
	if typ == "rich_text_field" {
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil || doc["type"] != "doc" || !safeAttributes(doc) {
			return false
		}
		_, err := refs.CustomRichText(doc)
		return err == nil
	}
	var v map[string]string
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	switch typ {
	case "link":
		return len(v) == 2 && strings.TrimSpace(v["text"]) != "" && ValidProductLiteral("single_line_text_field", v["text"]) && refs.CustomDataURL(v["url"], false)
	case "money":
		code := v["currency_code"]
		unit, err := currency.ParseISO(code)
		if len(v) != 2 || err != nil || unit == currency.XXX || unit.String() != code || !exactDecimal.MatchString(v["amount"]) {
			return false
		}
		scale, _ := currency.Standard.Rounding(unit)
		_, fraction, _ := strings.Cut(v["amount"], ".")
		return len(fraction) <= scale
	case "rating":
		if len(v) != 3 || v["scale_min"] != "1" || v["scale_max"] != "5" {
			return false
		}
		for _, k := range []string{"scale_min", "scale_max", "value"} {
			if !exactDecimal.MatchString(v[k]) {
				return false
			}
		}
		min, _ := new(big.Rat).SetString(v["scale_min"])
		max, _ := new(big.Rat).SetString(v["scale_max"])
		value, _ := new(big.Rat).SetString(v["value"])
		return min.Cmp(max) < 0 && min.Cmp(value) <= 0 && value.Cmp(max) <= 0
	}
	return len(v) == 2 && exactDecimal.MatchString(v["value"]) && slices.Contains(measurementUnits[typ], v["unit"])
}

// Check before jsonb can silently discard duplicate properties.
func uniqueKeys(raw []byte) bool {
	if !json.Valid(raw) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var walk func(int) bool
	walk = func(depth int) bool {
		tok, err := d.Token()
		if err != nil || depth > 96 {
			return false
		}
		if tok != json.Delim('{') && tok != json.Delim('[') {
			return true
		}
		keys := map[string]bool{}
		for d.More() {
			if tok == json.Delim('{') {
				key, err := d.Token()
				if err != nil || keys[key.(string)] {
					return false
				}
				keys[key.(string)] = true
			}
			if !walk(depth + 1) {
				return false
			}
		}
		_, err = d.Token()
		return err == nil
	}
	return walk(0)
}

func safeAttributes(node map[string]any) bool {
	if attrs, ok := node["attrs"]; ok {
		fields, ok := attrs.(map[string]any)
		if !ok {
			return false
		}
		for k := range fields {
			switch k {
			case "level", "src", "alt", "title", "href", "target", "rel", "class", "colspan", "rowspan", "colwidth", "start", "type", "textAlign", "language", "width", "height":
			default:
				return false
			}
		}
	}
	for _, key := range []string{"content", "marks"} {
		if raw, ok := node[key]; ok {
			children, ok := raw.([]any)
			if !ok {
				return false
			}
			for _, c := range children {
				obj, ok := c.(map[string]any)
				if !ok || !safeAttributes(obj) {
					return false
				}
			}
		}
	}
	return true
}
