package settings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/refs"
)

// Setting values are untrusted: the editor only offers schema-conforming
// values, but the CLI and the API accept any JSON. A value reaches HTML
// attributes, tag names and CSS, so saving refuses values outside their
// schema (SettingValueProblem) and rendering replaces stored ones that slipped
// in earlier with the schema default (SanitizeSettingValues). Only the types
// listed here are checked; other types keep their own rules.

// SettingValueProblem reports why a stored literal value does not fit its
// schema field, or "" when it fits. nil (unset) always fits.
func SettingValueProblem(f ContentField, value interface{}) string {
	if value == nil {
		return ""
	}
	switch f.Type {
	case "url":
		s, ok := value.(string)
		if ok && hasInlineLiquid(s) {
			// Inline Liquid resolves at render, where its result must pass the
			// same link rule.
			return ""
		}
		if !ok || !SafeSettingURL(s) {
			return "links must be http(s), mailto:, tel: or sms: URLs, or a site path starting with /"
		}
	case "select", "radio":
		options, ok := optionValues(f.Options)
		if !ok {
			return ""
		}
		for _, option := range options {
			if sameSettingValue(option, value) {
				return ""
			}
		}
		return fmt.Sprintf("must be one of the setting's options (%s)", strings.Join(optionLabels(options), ", "))
	case "range":
		n, ok := SettingNumber(value)
		if !ok {
			return "expected a number"
		}
		min, hasMin := SettingNumber(f.Min)
		max, hasMax := SettingNumber(f.Max)
		if (hasMin && n < min) || (hasMax && n > max) {
			return fmt.Sprintf("must be between %v and %v", f.Min, f.Max)
		}
		if step, ok := SettingNumber(f.Step); ok && step > 0 && hasMin {
			k := (n - min) / step
			if math.Abs(k-math.Round(k)) > 1e-6 {
				return fmt.Sprintf("must be a step of %v from %v", f.Step, f.Min)
			}
		}
	case "color":
		s, ok := value.(string)
		if !ok {
			return "expected a hex color like #1a2b3c"
		}
		if _, hex := ParseHexColor(s); !hex && s != "" {
			return "expected a hex color like #1a2b3c"
		}
	case "color_background":
		s, ok := value.(string)
		if !ok || !SafeCSSBackground(s) {
			return "expected a hex color or a CSS gradient"
		}
	}
	return ""
}

// SanitizeSettingValues replaces stored literal values that do not fit their
// schema with the field's default (a url with an empty link). Dynamic source
// bindings are left to dynamic resolution.
func SanitizeSettingValues(settings map[string]interface{}, fields []ContentField) {
	for _, f := range fields {
		value, ok := settings[f.ID]
		if f.ID == "" || !ok || refs.IsDataBinding(value) || SettingValueProblem(f, value) == "" {
			continue
		}
		switch {
		case f.Type == "url":
			settings[f.ID] = ""
		case f.Default != nil && SettingValueProblem(f, f.Default) == "":
			settings[f.ID] = normalizeNumber(f.Default)
		default:
			settings[f.ID] = nil
		}
	}
}

// constrainedField decodes only what value checks need, so labels or other
// presentation fields of any shape never stop the decode.
type constrainedField struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	Default    interface{}     `json:"default"`
	Options    interface{}     `json:"options"`
	Min        interface{}     `json:"min"`
	Max        interface{}     `json:"max"`
	Step       interface{}     `json:"step"`
	Definition json.RawMessage `json:"definition"`
}

func (c constrainedField) field() ContentField {
	return ContentField{ID: c.ID, Type: c.Type, Default: c.Default, Options: c.Options, Min: c.Min, Max: c.Max, Step: c.Step, Definition: c.Definition}
}

// DefinitionFields decodes a color_scheme_group definition; a malformed one
// yields no fields.
func DefinitionFields(f ContentField) []ContentField {
	var raw []constrainedField
	if len(f.Definition) == 0 || json.Unmarshal(f.Definition, &raw) != nil {
		return nil
	}
	fields := make([]ContentField, 0, len(raw))
	for _, c := range raw {
		fields = append(fields, c.field())
	}
	return fields
}

// sanitizeSchemeGroup applies the color_scheme_group definition to each
// stored scheme's settings.
func sanitizeSchemeGroup(value interface{}, definition []ContentField) {
	for _, scheme := range SchemeGroupSettings(value) {
		for _, f := range definition {
			if v, ok := scheme[f.ID]; ok && v != nil && SettingValueProblem(f, v) != "" {
				if f.Default != nil && SettingValueProblem(f, f.Default) == "" {
					scheme[f.ID] = f.Default
				} else {
					delete(scheme, f.ID)
				}
			}
		}
	}
}

// SchemeGroupSettings returns each scheme's settings map, keyed by scheme id.
func SchemeGroupSettings(value interface{}) map[string]map[string]interface{} {
	var schemes map[string]interface{}
	switch group := value.(type) {
	case *OrderedSchemeGroup:
		schemes = group.Values
	case map[string]interface{}:
		schemes = group
	}
	out := map[string]map[string]interface{}{}
	for id, raw := range schemes {
		scheme, _ := raw.(map[string]interface{})
		if settings, ok := scheme["settings"].(map[string]interface{}); ok {
			out[id] = settings
		}
	}
	return out
}

// SafeSettingURL reports whether a url setting value may be printed as a
// link: what custom data allows (http(s) with a host, mailto:, tel:, sms:),
// plus site paths starting with a single "/".
func SafeSettingURL(s string) bool {
	if s == "" || refs.CustomDataURL(s, false) {
		return true
	}
	if len(s) > 2048 || strings.ContainsAny(s, `\"'<>`+"`") || strings.IndexFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return false
	}
	if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "" && u.Host == "" && u.User == nil
}

func hasInlineLiquid(s string) bool {
	return strings.Contains(s, "{{") || strings.Contains(s, "{%")
}

// cssBackgroundFunctions are the CSS functions a color_background value may
// call: gradients and color notations. url(), image(), var(), expression()
// and everything else are refused.
var cssBackgroundFunctions = map[string]bool{
	"linear-gradient": true, "radial-gradient": true, "conic-gradient": true,
	"repeating-linear-gradient": true, "repeating-radial-gradient": true, "repeating-conic-gradient": true,
	"rgb": true, "rgba": true, "Hsl": true, "hsla": true, "hwb": true, "lab": true, "lch": true, "oklab": true, "oklch": true,
	"color-mix": true,
}

// SafeCSSBackground reports whether a color_background value is a hex color
// or a gradient/color expression built only from allowed functions, words,
// numbers, units, '#', '%', ',', '.', '/', '+', '-' and balanced parentheses —
// never ; { } < > quotes, backslashes or url().
func SafeCSSBackground(s string) bool {
	if s == "" {
		return true
	}
	if len(s) > 1024 {
		return false
	}
	if _, ok := ParseHexColor(s); ok {
		return true
	}
	depth := 0
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case isCSSLetter(c) || c == '-' && i+1 < len(s) && (isCSSLetter(s[i+1]) || s[i+1] == '-'):
			j := i
			for j < len(s) && isCSSWordByte(s[j]) {
				j++
			}
			word := strings.ToLower(s[i:j])
			if j < len(s) && s[j] == '(' && !cssBackgroundFunctions[word] {
				return false
			}
			if word == "url" || word == "expression" || word == "var" || word == "env" || word == "attr" {
				return false
			}
			i = j
		case c == '(':
			depth++
			if depth > 4 {
				return false
			}
			i++
		case c == ')':
			depth--
			if depth < 0 {
				return false
			}
			i++
		case c >= '0' && c <= '9', c == '#', c == '%', c == ',', c == '.', c == '/', c == '+', c == '-', c == ' ':
			i++
		default:
			return false
		}
	}
	return depth == 0
}

func isCSSLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func isCSSWordByte(c byte) bool {
	return isCSSLetter(c) || c >= '0' && c <= '9' || c == '-'
}

// optionValues reads a select schema's option values; false when the schema
// declares no usable options (the schema validator reports that).
func optionValues(raw interface{}) ([]interface{}, bool) {
	list, ok := raw.([]interface{})
	if !ok || len(list) == 0 {
		return nil, false
	}
	out := make([]interface{}, 0, len(list))
	for _, item := range list {
		option, ok := item.(map[string]interface{})
		if !ok {
			return nil, false
		}
		out = append(out, option["value"])
	}
	return out, true
}

func optionLabels(options []interface{}) []string {
	out := make([]string, 0, len(options))
	for _, option := range options {
		b, _ := json.Marshal(option)
		out = append(out, string(b))
	}
	return out
}

// sameSettingValue compares JSON scalars; numbers compare by value whether
// they arrived as float64 or as normalized ints.
func sameSettingValue(a, b interface{}) bool {
	if x, ok := SettingNumber(a); ok {
		y, ok := SettingNumber(b)
		return ok && x == y
	}
	switch x := a.(type) {
	case string:
		y, ok := b.(string)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	}
	return false
}

func SettingNumber(v interface{}) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

// SettingPointer matches the issue pointers that name one stored setting
// value: in a JSON template or section group, and in settings_data.json.
var SettingPointer = regexp.MustCompile(`^/sections/[^/]+(/blocks/[^/]+)*/settings/[^/]+$`)

// WithoutUnchangedSettingIssues drops issues about setting values that are
// the same as in baseline, the theme as stored before this change. Value
// checks apply to new saves: a value stored before a check existed keeps the
// theme saveable and renders as its default (SanitizeSettingValues), while a
// new or changed value must pass. current and baseline map theme paths to
// document bodies.
func WithoutUnchangedSettingIssues(issues []themeproto.Issue, current, baseline map[string][]byte) []themeproto.Issue {
	docs := map[string]interface{}{}
	parse := func(side string, files map[string][]byte, p string) interface{} {
		key := side + "\x00" + p
		if doc, ok := docs[key]; ok {
			return doc
		}
		var doc interface{}
		if body, ok := files[p]; ok {
			_ = json.Unmarshal(themeproto.StripJSONComments(body), &doc)
		}
		docs[key] = doc
		return doc
	}
	var out []themeproto.Issue
	for _, issue := range issues {
		if isSettingIssue(issue) {
			now, ok := SettingAt(parse("current", current, issue.Path), issue.Path, issue.Pointer)
			before, had := SettingAt(parse("baseline", baseline, issue.Path), issue.Path, issue.Pointer)
			if ok && had && sameJSON(now, before) {
				continue
			}
		}
		out = append(out, issue)
	}
	return out
}

func isSettingIssue(issue themeproto.Issue) bool {
	switch {
	case issue.Path == "config/settings_data.json":
		return strings.HasPrefix(issue.Pointer, "/current/")
	case strings.HasPrefix(issue.Path, "templates/"), strings.HasPrefix(issue.Path, "sections/"):
		return strings.HasSuffix(issue.Path, ".json") && SettingPointer.MatchString(issue.Pointer)
	}
	return false
}

// SettingAt reads the value at an issue pointer. settings_data.json pointers
// name the active settings ("/current/..."), which may be a named preset.
func SettingAt(doc interface{}, p, pointer string) (interface{}, bool) {
	segments := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	if p == "config/settings_data.json" {
		root, _ := doc.(map[string]interface{})
		if name, ok := root["current"].(string); ok {
			segments = append([]string{"presets", name}, segments[1:]...)
		}
	}
	node := doc
	for _, segment := range segments {
		m, ok := node.(map[string]interface{})
		if !ok {
			return nil, false
		}
		if node, ok = m[segment]; !ok {
			return nil, false
		}
	}
	return node, true
}

func sameJSON(a, b interface{}) bool {
	x, err := json.Marshal(a)
	if err != nil {
		return false
	}
	y, err := json.Marshal(b)
	return err == nil && bytes.Equal(x, y)
}
