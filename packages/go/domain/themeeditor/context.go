// Package themeeditor is the theme editor's server side shared by the Admin
// API and the local editor in `merqa theme dev` (architecture §4.3): the
// editing context built from a theme's files, and the overlay of unsaved
// documents that previews render. It reads only theme files; where they
// come from (database, workspace) and where saves go stay with the caller.
package themeeditor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"sort"
	"strings"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/settings"
)

// Document is one file the editor edits, with the hash a save must expect.
type Document struct {
	Path    string `json:"path"`
	SHA256  string `json:"sha256"`
	Content string `json:"content"`
}

type Template struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Layout string `json:"layout"`
}

type SectionGroup struct {
	Name string `json:"name"`
	Path string `json:"path"`
	// Type is the group's placement type, matched by enabled_on.groups.
	Type  string `json:"type"`
	Label string `json:"label"`
}

// Context is everything the editor needs to edit one theme.
type Context struct {
	ContractVersion int                      `json:"contract_version"`
	Templates       []Template               `json:"templates"`
	SectionGroups   []SectionGroup           `json:"section_groups"`
	LayoutGroups    map[string][]string      `json:"layout_groups"`
	Documents       []Document               `json:"documents"`
	SectionSchemas  map[string]SectionSchema `json:"section_schemas"`
	BlockSchemas    map[string]BlockSchema   `json:"block_schemas"`
	SettingsSchema  []SettingsGroup          `json:"settings_schema"`
}

// File is a theme file. An empty SHA256 is computed from Content.
type File struct {
	Path    string
	SHA256  string
	Content []byte
}

// SHA256 is the hex digest the editor and saves compare.
func SHA256(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// IsDocument reports whether the editor edits (and may overlay and save)
// the file: JSON templates, section groups, settings data, the checkout
// and account layouts, and the market override files
// (packages/contracts/theme-market-overrides.md).
func IsDocument(p string) bool {
	return isTemplate(p) || isSectionGroup(p) || p == SettingsDataPath || p == settings.CheckoutLayoutPath || p == settings.AccountsLayoutPath || settings.IsMarketFile(p)
}

// SettingsDataPath holds the theme's global setting values.
const SettingsDataPath = "config/settings_data.json"

// needed reports whether the editor reads the file.
func needed(p string) bool {
	return IsDocument(p) || p == "config/settings_schema.json" || settings.IsSchemaLocale(p) ||
		(strings.HasSuffix(p, ".liquid") && (strings.HasPrefix(p, "sections/") || strings.HasPrefix(p, "blocks/") || strings.HasPrefix(p, "layout/")))
}

// ContextFromReader builds the context from the theme directories a reader
// lists, in path order, with schema strings in locale (BuildLocalizedContext).
func ContextFromReader(ctx context.Context, r themeproto.Reader, locale string) (Context, error) {
	var paths []string
	for _, dir := range []string{"blocks", "config", "layout", "locales", "sections", "templates", "templates/customers"} {
		listed, err := r.ListFiles(ctx, dir)
		if err != nil {
			return Context{}, err
		}
		paths = append(paths, listed...)
	}
	sort.Strings(paths)
	files := make([]File, 0, len(paths))
	for _, p := range paths {
		if !needed(p) {
			continue
		}
		content, err := r.GetThemeFile(ctx, p)
		if err != nil {
			return Context{}, err
		}
		files = append(files, File{Path: p, Content: content})
	}
	return buildContext(ctx, files, locale, r)
}

// BuildLocalizedContext builds a snapshot from stored documents, preserving
// their order and hashes.
func BuildLocalizedContext(ctx context.Context, files []File, locale string) (Context, error) {
	docs := make(map[string][]byte, len(files))
	for _, f := range files {
		if needed(f.Path) {
			docs[f.Path] = f.Content
		}
	}
	return buildContext(ctx, files, locale, themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: docs})
}

func buildContext(ctx context.Context, files []File, locale string, r themeproto.Reader) (Context, error) {
	schemas, err := client.Schemas(ctx, r)
	if err != nil {
		return Context{}, err
	}
	out := Context{
		Templates: []Template{}, SectionGroups: []SectionGroup{}, LayoutGroups: map[string][]string{},
		Documents: []Document{}, SectionSchemas: map[string]SectionSchema{}, BlockSchemas: map[string]BlockSchema{},
		SettingsSchema: []SettingsGroup{},
	}
	document := func(f File) Document {
		sum := f.SHA256
		if sum == "" {
			sum = SHA256(f.Content)
		}
		return Document{Path: f.Path, SHA256: sum, Content: string(f.Content)}
	}
	schemaLocales := map[string][]byte{}
	for _, f := range files {
		if settings.IsSchemaLocale(f.Path) {
			schemaLocales[f.Path] = f.Content
		}
	}
	for _, f := range files {
		name := strings.TrimSuffix(path.Base(f.Path), path.Ext(f.Path))
		switch {
		case settings.IsMarketFile(f.Path):
			out.Documents = append(out.Documents, document(f))
		case isTemplate(f.Path):
			layout := "theme"
			if tpl, err := settings.ParseTemplate(f.Content); err == nil {
				layout, _ = tpl.LayoutName()
			}
			out.Templates = append(out.Templates, Template{Name: templateName(f.Path), Path: f.Path, Layout: layout})
			out.Documents = append(out.Documents, document(f))
		case isSectionGroup(f.Path):
			var meta struct{ Type, Name string }
			_ = json.Unmarshal(themeproto.StripJSONComments(f.Content), &meta)
			out.SectionGroups = append(out.SectionGroups, SectionGroup{Name: name, Path: f.Path, Type: meta.Type, Label: meta.Name})
			out.Documents = append(out.Documents, document(f))
		case f.Path == SettingsDataPath || f.Path == settings.CheckoutLayoutPath || f.Path == settings.AccountsLayoutPath:
			out.Documents = append(out.Documents, document(f))
		case f.Path == "config/settings_schema.json":
			out.SettingsSchema, out.ContractVersion = settingsSchema(f.Content)
		case strings.HasPrefix(f.Path, "sections/") && strings.HasSuffix(f.Path, ".liquid"):
			if schema, ok := sectionSchema(name, schemas[f.Path]); ok {
				out.SectionSchemas[name] = schema
			}
		case strings.HasPrefix(f.Path, "blocks/") && strings.HasSuffix(f.Path, ".liquid"):
			if schema, ok := blockSchema(name, schemas[f.Path]); ok {
				out.BlockSchemas[name] = schema
			}
		case strings.HasPrefix(f.Path, "layout/") && strings.HasSuffix(f.Path, ".liquid"):
			out.LayoutGroups[name] = orEmptyStrings(schemas[f.Path].Groups)
		}
	}
	localize(&out, settings.SchemaLocale(schemaLocales, locale))
	return out, nil
}

func orEmptyStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
