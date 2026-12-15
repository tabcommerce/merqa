package settings

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"tabcommerce.io/themeproto"
)

// Schema translations (docs/theme-development/README.md "Schema translations"):
// a schema string written "t:<key>" (a section, block, preset or settings group
// name; a setting's label, info, placeholder, unit or header/paragraph content;
// an option label; a preset category) names a key in locales/<code>.schema.json.
// Only the editor and the Admin read schema strings, so storefront rendering
// never resolves them.

// SchemaKeyPrefix marks a schema string that is a translation key.
const SchemaKeyPrefix = "t:"

const schemaLocaleSuffix = ".schema.json"

// IsSchemaLocale reports whether p is a schema translation file:
// locales/<code>.schema.json or locales/<code>.default.schema.json.
func IsSchemaLocale(p string) bool {
	dir, name := path.Split(p)
	return dir == "locales/" && strings.HasSuffix(name, schemaLocaleSuffix) && len(name) > len(schemaLocaleSuffix)
}

// SchemaLocale flattens the schema translations for code from a theme's files
// (path → content): the default schema locale (locales/*.default.schema.json),
// overlaid by the first valid candidate for the requested locale. Blank
// translations fall back to the default locale.
func SchemaLocale(files map[string][]byte, code string) map[string]string {
	flat := map[string]string{}
	var defaults []string
	for p := range files {
		if IsSchemaLocale(p) && strings.HasSuffix(p, ".default"+schemaLocaleSuffix) {
			defaults = append(defaults, p)
		}
	}
	sort.Strings(defaults)
	base := ""
	for _, name := range defaults {
		if mergeSchemaLocale(files[name], flat) {
			base = name
			break
		}
	}
	for _, candidate := range LocaleCandidates(code) {
		for _, name := range []string{"locales/" + candidate + schemaLocaleSuffix, "locales/" + candidate + ".default" + schemaLocaleSuffix} {
			if name == base {
				return flat
			}
			if body, ok := files[name]; ok && mergeSchemaLocale(body, flat) {
				return flat
			}
		}
	}
	return flat
}

// LoadSchemaLocale is SchemaLocale over a theme reader.
func LoadSchemaLocale(ctx context.Context, reader themeproto.Reader, code string) (map[string]string, error) {
	listed, err := reader.ListFiles(ctx, "locales/")
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, p := range listed {
		if !IsSchemaLocale(p) {
			continue
		}
		body, err := reader.GetThemeFile(ctx, p)
		if errors.Is(err, themeproto.ErrThemeFileNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		files[p] = body
	}
	return SchemaLocale(files, code), nil
}

func mergeSchemaLocale(body []byte, into map[string]string) bool {
	var tree map[string]any
	if json.Unmarshal(themeproto.StripJSONComments(body), &tree) != nil || tree == nil {
		return false
	}
	translations := map[string]string{}
	flattenLocale("", tree, translations)
	for key, text := range translations {
		if strings.TrimSpace(text) != "" {
			into[key] = text
		}
	}
	return true
}

// SchemaText resolves one schema string: a "t:" key from the translations, else
// the key's last segment made readable ("t:labels.text_color" → "Text color"),
// so a missing key never reaches the merchant as "t:…". Other strings are
// returned as written.
func SchemaText(s string, translations map[string]string) string {
	key, ok := strings.CutPrefix(s, SchemaKeyPrefix)
	if !ok {
		return s
	}
	key = strings.TrimSpace(key)
	if text := translations[key]; strings.TrimSpace(text) != "" {
		return text
	}
	last := key[strings.LastIndex(key, ".")+1:]
	words := strings.Fields(strings.NewReplacer("_", " ", "-", " ").Replace(last))
	if len(words) == 0 {
		return ""
	}
	readable := strings.Join(words, " ")
	r, size := utf8.DecodeRuneInString(readable)
	return string(unicode.ToUpper(r)) + readable[size:]
}
