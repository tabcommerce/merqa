package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"tabcommerce.io/themeproto"
)

// LoadSettings resolves the global theme settings: defaults declared in
// config/settings_schema.json, overlaid by the active values from
// config/settings_data.json ("current" is either an inline object or the
// name of an entry in "presets"). Missing files contribute nothing.
// Resource references (logo image, menus) stay unresolved {kind, id} values;
// the renderer swaps in page data.
func LoadSettings(ctx context.Context, reader themeproto.Reader) (map[string]any, error) {
	return LoadWith(ctx, reader, nil)
}
func LoadWith(ctx context.Context, reader themeproto.Reader, convert func(context.Context, map[string]any, map[string]string)) (map[string]any, error) {
	settings, types, fields, err := ReadSettingsSchema(ctx, reader)
	if err != nil {
		return nil, err
	}

	current, err := loadSettingsData(ctx, reader, types)
	if err != nil {
		return nil, err
	}
	for k, v := range current {
		settings[k] = v
	}
	// Stored values outside their schema (saved before save-time checks)
	// render as the default.
	sanitizeGlobalSettings(settings, fields)

	// Typed conversion (Color / Font / scheme drops) after the merge so
	// both defaults and data values get shaped.
	if convert != nil {
		convert(ctx, settings, types)
	} else {
		for k, v := range settings {
			switch types[k] {
			case "color", "color_background":
				if s, ok := v.(string); ok && s != "" {
					if c, valid := ParseHexColor(s); valid {
						settings[k] = c
					} else if types[k] == "color" || !SafeCSSBackground(s) {
						settings[k] = nil
					}
				}
			case "color_scheme_group":
				switch group := v.(type) {
				case *OrderedSchemeGroup:
					settings[k] = SchemeList(group.Values, group.IDs)
				case map[string]any:
					settings[k] = SchemeList(group, nil)
				}
			case "url":
				if s, ok := v.(string); ok && !SafeSettingURL(s) {
					settings[k] = ""
				}
			}
		}
	}
	return settings, nil
}

// SettingTypesFrom returns the id → type map of the global settings, for
// resolving resource references. A malformed schema yields no types; load
// errors surface through LoadSettings.
func SettingTypesFrom(ctx context.Context, reader themeproto.Reader) map[string]string {
	_, types, _ := LoadSettingsSchema(ctx, reader)
	return types
}

// LoadSettingsSchema reads config/settings_schema.json and returns both
// the declared defaults and the id→type map used for typed conversion.
func LoadSettingsSchema(ctx context.Context, reader themeproto.Reader) (map[string]interface{}, map[string]string, error) {
	defaults, types, _, err := ReadSettingsSchema(ctx, reader)
	return defaults, types, err
}

// ReadSettingsSchema also returns the setting fields with their value
// constraints (setting_values.go).
func ReadSettingsSchema(ctx context.Context, reader themeproto.Reader) (map[string]interface{}, map[string]string, []ContentField, error) {
	// Every render and every ref collection asks, and the schema is the largest JSON file of a
	// theme: decoded once per stored version (themeproto.Memoizer), each time on any other reader.
	schema, err := memoized(reader, "settings_schema", func() (*settingsSchema, error) {
		defaults, types, fields, err := decodeSettingsSchema(ctx, reader)
		return &settingsSchema{defaults, types, fields}, err
	})
	if err != nil {
		return nil, nil, nil, err
	}
	// LoadSettings fills and converts the defaults in place, so each caller gets its own; types
	// and fields are only read.
	return CloneSettingValue(schema.defaults).(map[string]interface{}), schema.types, schema.fields, nil
}

type settingsSchema struct {
	defaults map[string]interface{}
	types    map[string]string
	fields   []ContentField
}

// CloneSettingValue copies a decoded JSON value (maps and slices; the rest are values).
func CloneSettingValue(v interface{}) interface{} {
	switch v := v.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(v))
		for k, item := range v {
			out[k] = CloneSettingValue(item)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(v))
		for i, item := range v {
			out[i] = CloneSettingValue(item)
		}
		return out
	}
	return v
}

func decodeSettingsSchema(ctx context.Context, reader themeproto.Reader) (map[string]interface{}, map[string]string, []ContentField, error) {
	defaults := map[string]interface{}{}
	types := map[string]string{}
	body, err := reader.GetThemeFile(ctx, "config/settings_schema.json")
	if err != nil {
		if errors.Is(err, themeproto.ErrThemeFileNotFound) {
			return defaults, types, nil, nil
		}
		return nil, nil, nil, err
	}

	var groups []struct {
		Settings []struct {
			ID      string
			Type    string
			Default any
		} `json:"settings"`
	}
	normalized := themeproto.StripJSONComments(body)
	if err := json.Unmarshal(normalized, &groups); err != nil {
		return nil, nil, nil, fmt.Errorf("theme: parse settings_schema.json: %w", err)
	}
	for _, group := range groups {
		for _, s := range group.Settings {
			if s.ID == "" {
				continue
			}
			if s.Type != "" {
				types[s.ID] = s.Type
			}
			if s.Default != nil {
				defaults[s.ID] = s.Default
			}
		}
	}
	// Constraints decode separately: a malformed constraint must not change
	// what the declared types and defaults are.
	var constrained []struct {
		Settings []constrainedField `json:"settings"`
	}
	var fields []ContentField
	if json.Unmarshal(normalized, &constrained) == nil {
		for _, group := range constrained {
			for _, f := range group.Settings {
				fields = append(fields, f.field())
			}
		}
	}
	return defaults, types, fields, nil
}

// sanitizeGlobalSettings applies the global setting schema to stored values,
// including each color scheme's settings.
func sanitizeGlobalSettings(settings map[string]interface{}, fields []ContentField) {
	SanitizeSettingValues(settings, fields)
	for _, f := range fields {
		if f.Type == "color_scheme_group" {
			sanitizeSchemeGroup(settings[f.ID], DefinitionFields(f))
		}
	}
}

func loadSettingsData(ctx context.Context, reader themeproto.Reader, types map[string]string) (map[string]interface{}, error) {
	raw, err := LoadActiveSettingsData(ctx, reader)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return map[string]interface{}{}, nil
	}
	return decodeSettingsObject(raw, types)
}

// LoadActiveSettingsData resolves settings_data.json's current value to the
// active object, whether current is inline JSON or a named preset.
func LoadActiveSettingsData(ctx context.Context, reader themeproto.Reader) (json.RawMessage, error) {
	body, err := reader.GetThemeFile(ctx, "config/settings_data.json")
	if err != nil {
		if errors.Is(err, themeproto.ErrThemeFileNotFound) {
			return nil, nil
		}
		return nil, err
	}

	var data struct {
		Current json.RawMessage            `json:"current"`
		Presets map[string]json.RawMessage `json:"presets"`
	}
	if err := json.Unmarshal(themeproto.StripJSONComments(body), &data); err != nil {
		return nil, fmt.Errorf("theme: parse settings_data.json: %w", err)
	}

	var inline map[string]json.RawMessage
	if json.Unmarshal(data.Current, &inline) == nil {
		return data.Current, nil
	}

	var presetName string
	if json.Unmarshal(data.Current, &presetName) == nil {
		if preset, ok := data.Presets[presetName]; ok {
			return preset, nil
		}
		return nil, fmt.Errorf("theme: settings preset %q not found", presetName)
	}

	return nil, fmt.Errorf("theme: unrecognized settings_data.json current value")
}

// decodeSettingsObject retains the source order of color_scheme_group
// objects. encoding/json maps deliberately do not preserve order, but Shopify
// makes the first scheme the :root palette, so the order is observable.
func decodeSettingsObject(raw json.RawMessage, types map[string]string) (map[string]interface{}, error) {
	var settings map[string]interface{}
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil, err
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for id, typ := range types {
		if typ != "color_scheme_group" {
			continue
		}
		value, ok := fields[id]
		if !ok {
			continue
		}
		ordered, err := decodeOrderedSchemeGroup(value)
		if err != nil {
			return nil, fmt.Errorf("theme: parse color scheme group %q: %w", id, err)
		}
		settings[id] = ordered
	}
	return settings, nil
}

// parentLanguages are the CLDR parent locales a language falls back to after
// itself: Norwegian Bokmål (nb) and Nynorsk (nn) inherit from "no", whose data
// is Bokmål's, so a theme's nb.json or no.json serves every Norwegian market.
var parentLanguages = map[string][]string{"nb": {"no"}, "nn": {"no", "nb"}, "no": {"nb"}}

// LocaleCandidates lists the locale file names (without .json) tried for
// code, most specific first: the code itself (fr_FR), its BCP 47 form
// (fr-FR), its language (fr), then the language's CLDR parent (nn → no, nb).
func LocaleCandidates(code string) []string {
	dashed := strings.ReplaceAll(code, "_", "-")
	language, _, _ := strings.Cut(dashed, "-")
	var out []string
	for _, candidate := range append([]string{code, dashed, language}, parentLanguages[strings.ToLower(language)]...) {
		if candidate != "" && !slices.Contains(out, candidate) {
			out = append(out, candidate)
		}
	}
	return out
}

// LoadLocale flattens the theme's translations for code into dotted keys
// for the t filter. code may be a WordPress locale (fr_FR), a BCP 47 tag
// (fr-FR) or a language (fr): the first of locales/<fr_FR|fr-FR|fr>.json
// (or .default.json) found wins, then the language's CLDR parent (Norwegian:
// LocaleCandidates), and keys it lacks fall back to the theme's default
// locale (locales/*.default.json).
func LoadLocale(ctx context.Context, reader themeproto.Reader, code string) (map[string]string, error) {
	flat := map[string]string{}
	defaults, err := reader.ListFiles(ctx, "locales/")
	if err != nil {
		return nil, err
	}
	var base string
	for _, name := range defaults {
		if strings.HasSuffix(name, ".default.json") && !strings.Contains(strings.TrimPrefix(name, "locales/"), "/") {
			base = name
			break
		}
	}
	if base != "" {
		if err := readLocale(ctx, reader, base, flat); err != nil {
			return nil, err
		}
	}
	return loadSelectedLocale(ctx, reader, code, base, flat)
}

// LoadSelectedLocale returns only the first matching locale, without filling
// gaps from the theme's default language. Checkout can fill such gaps from
// the platform's translations in this language first.
func LoadSelectedLocale(ctx context.Context, reader themeproto.Reader, code string) (map[string]string, error) {
	return loadSelectedLocale(ctx, reader, code, "", map[string]string{})
}

func loadSelectedLocale(ctx context.Context, reader themeproto.Reader, code, base string, flat map[string]string) (map[string]string, error) {
	for _, candidate := range LocaleCandidates(code) {
		for _, name := range []string{"locales/" + candidate + ".json", "locales/" + candidate + ".default.json"} {
			if name == base {
				return flat, nil
			}
			err := readLocale(ctx, reader, name, flat)
			if err == nil {
				return flat, nil
			}
			if !errors.Is(err, themeproto.ErrThemeFileNotFound) {
				return nil, err
			}
		}
	}
	return flat, nil
}

func readLocale(ctx context.Context, reader themeproto.Reader, name string, into map[string]string) error {
	// Cache one file, never the caller's merged fallback or requested locale.
	flat, err := memoized(reader, "locale\x00"+name, func() (map[string]string, error) {
		body, err := reader.GetThemeFile(ctx, name)
		if err != nil {
			return nil, err
		}
		var tree map[string]interface{}
		if err := json.Unmarshal(themeproto.StripJSONComments(body), &tree); err != nil {
			return nil, fmt.Errorf("theme: parse %s: %w", name, err)
		}
		out := make(map[string]string)
		flattenLocale("", tree, out)
		return out, nil
	})
	if err != nil {
		return err
	}
	maps.Copy(into, flat)
	return nil
}

func flattenLocale(prefix string, node map[string]interface{}, out map[string]string) {
	for k, v := range node {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		switch val := v.(type) {
		case string:
			out[key] = val
		case map[string]interface{}:
			flattenLocale(key, val, out)
		}
	}
}

// Runs compute once per key on a reader that says its files never change
// (themeproto.Memoizer), and every time on any other reader. Callers hand out copies.
func memoized[T any](reader themeproto.Reader, key string, compute func() (T, error)) (T, error) {
	m, ok := reader.(themeproto.Memoizer)
	if !ok {
		return compute()
	}
	v, err := m.Memo(key, func() (any, error) { return compute() })
	if err != nil {
		var zero T
		return zero, err
	}
	return v.(T), nil
}

func normalizeNumber(v interface{}) interface{} {
	if f, ok := v.(float64); ok && f == float64(int(f)) {
		return int(f)
	}
	return v
}
