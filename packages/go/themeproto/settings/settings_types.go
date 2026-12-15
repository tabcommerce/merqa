package settings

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

type OrderedSchemeGroup struct {
	IDs    []string
	Values map[string]interface{}
}

func decodeOrderedSchemeGroup(raw json.RawMessage) (*OrderedSchemeGroup, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	opening, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if opening != json.Delim('{') {
		return nil, fmt.Errorf("expected object")
	}

	group := &OrderedSchemeGroup{Values: map[string]interface{}{}}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		id, ok := key.(string)
		if !ok {
			return nil, fmt.Errorf("expected string key")
		}
		var scheme map[string]interface{}
		if err := decoder.Decode(&scheme); err != nil {
			return nil, err
		}
		group.IDs = append(group.IDs, id)
		group.Values[id] = scheme
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	return group, nil
}

// SchemeList converts settings_data's scheme map into the ordered list of
// {id, settings} drops that `{% for scheme in settings.color_schemes %}`
// expects, converting each color-looking value inside.
func SchemeList(schemes map[string]interface{}, ids []string) []interface{} {
	if ids == nil {
		ids = make([]string, 0, len(schemes))
		for id := range schemes {
			ids = append(ids, id)
		}
		sort.Strings(ids)
	}

	out := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		scheme, _ := schemes[id].(map[string]interface{})
		inner, _ := scheme["settings"].(map[string]interface{})
		converted := make(map[string]interface{}, len(inner))
		for k, v := range inner {
			if s, ok := v.(string); ok {
				if c, ok := ParseHexColor(s); ok {
					converted[k] = c
					continue
				}
				// Scheme values are colors and backgrounds printed into
				// <style>; other strings are dropped.
				if !SafeCSSBackground(s) {
					continue
				}
			}
			converted[k] = v
		}
		out = append(out, map[string]interface{}{
			"id":       id,
			"settings": converted,
		})
	}
	return out
}

// ParseHexColor builds a Color drop from "#rgb" / "#rrggbb".
func ParseHexColor(s string) (values.Color, bool) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "#") {
		return nil, false
	}
	hex := s[1:]
	if len(hex) == 3 {
		hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
	}
	if len(hex) != 6 {
		return nil, false
	}
	n, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return nil, false
	}
	r, g, b := int(n>>16&0xff), int(n>>8&0xff), int(n&0xff)
	hue, saturation, lightness := Hsl(r, g, b)
	return values.Color{
		"hue":        hue,
		"saturation": saturation,
		"lightness":  lightness,
		"hex":        s,
		"red":        r,
		"green":      g,
		"blue":       b,
		"alpha":      1.0,
		"rgb":        fmt.Sprintf("%d, %d, %d", r, g, b),
		"rgba":       fmt.Sprintf("%d, %d, %d, 1.0", r, g, b),
	}, true
}

// Hsl converts RGB to Shopify's color drop hue (0-360), saturation and
// lightness (0-100), rounded like Shopify's.
func Hsl(r, g, b int) (int, int, int) {
	rf, gf, bf := float64(r)/255, float64(g)/255, float64(b)/255
	max, min := math.Max(rf, math.Max(gf, bf)), math.Min(rf, math.Min(gf, bf))
	l := (max + min) / 2
	if max == min {
		return 0, 0, int(math.Round(l * 100))
	}
	d := max - min
	s := d / (1 - math.Abs(2*l-1))
	var h float64
	switch max {
	case rf:
		h = math.Mod((gf-bf)/d, 6)
	case gf:
		h = (bf-rf)/d + 2
	default:
		h = (rf-gf)/d + 4
	}
	h *= 60
	if h < 0 {
		h += 360
	}
	return int(math.Round(h)), int(math.Round(s * 100)), int(math.Round(l * 100))
}
