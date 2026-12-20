package themes

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/settings"
)

// ContentField is one translatable text setting of a theme (a section
// heading, an announcement) with its translation into one language
// (architecture §5.6; client.Translatable).
type ContentField struct {
	SourceDigest   string
	Status         string
	reviewedSource string
	File           string
	Section        string
	Block          string
	Setting        string
	Label          string
	HTML           bool
	Source         string
	Value          *string
}

// ThemeContent is a theme's translatable text in one language. Version is
// the hash of config/content.<locale>.json ("" before it exists).
type ThemeContent struct {
	ThemeID uuid.UUID
	Locale  string
	Version string
	Fields  []ContentField
}

// ContentValue sets (or, with a null value, clears) one translation.
type ContentValue struct {
	SourceDigest string
	File         string
	Section      string
	Block        string
	Setting      string
	Value        *string
}

func (s *Service) Content(ctx context.Context, storeID, themeID uuid.UUID, locale string) (ThemeContent, error) {
	_, docs, err := s.Documents(ctx, storeID, themeID)
	if err != nil {
		return ThemeContent{}, err
	}
	return contentOf(ctx, themeID, locale, docs)
}

func contentOf(ctx context.Context, themeID uuid.UUID, locale string, docs []Document) (ThemeContent, error) {
	mem, versions := translationDocuments(docs)
	items, err := client.Translatable(WorkerContext(ctx), mem)
	if err != nil {
		return ThemeContent{}, err
	}
	return localeContent(themeID, locale, versions[settings.ContentPath(locale)], mem, items)
}

func translationDocuments(docs []Document) (memTheme, map[string]string) {
	mem := memTheme{docs: map[string][]byte{}, assets: map[string]bool{}}
	versions := make(map[string]string, len(docs))
	for _, d := range docs {
		mem.docs[d.Path] = d.Content
		versions[d.Path] = d.SHA256
	}
	return mem, versions
}

// Both the workbench and readiness compare each value with this field's source digest.
func localeContent(themeID uuid.UUID, locale, version string, mem memTheme, items []settings.ContentItem) (ThemeContent, error) {
	current := settings.ContentTranslations{}
	if body, ok := mem.docs[settings.ContentPath(locale)]; ok {
		var err error
		if current, err = settings.ParseContentTranslations(body); err != nil {
			return ThemeContent{}, err
		}
	}
	out := ThemeContent{ThemeID: themeID, Locale: locale, Version: version, Fields: make([]ContentField, 0, len(items))}
	for _, it := range items {
		f := ContentField{File: it.File, Section: it.Section, Block: it.Block, Setting: it.Setting, Label: it.Label, Source: it.Source,
			SourceDigest: settings.ContentSourceDigest(it.Source), Status: "missing", HTML: it.Type == "richtext" || it.Type == "inline_richtext"}
		if v := lookup(current, it.File, it.Section, it.Block, it.Setting); v != "" {
			f.Value = &v
			tr := current[it.File][it.Section]
			if tr.SourceDigests != nil {
				if it.Block == "" {
					f.reviewedSource = tr.SourceDigests.Settings[it.Setting]
				} else {
					f.reviewedSource = tr.SourceDigests.Blocks[it.Block][it.Setting]
				}
			}
			f.Status = "unverified"
			if f.reviewedSource != "" {
				f.Status = "outdated"
				if f.reviewedSource == f.SourceDigest {
					f.Status = "current"
				}
			}
		}
		out.Fields = append(out.Fields, f)
	}
	return out, nil
}

func lookup(t settings.ContentTranslations, file, section, block, setting string) string {
	tr := t[file][section]
	if block == "" {
		return tr.Settings[setting]
	}
	return tr.Blocks[block][setting]
}

// SaveContent merges values into config/content.<locale>.json through Save:
// the file's hash is the version, so a concurrent edit conflicts; only the
// theme's own text settings can be written.
func (s *Service) SaveContent(ctx context.Context, storeID, themeID uuid.UUID, locale, version string, values []ContentValue) (ThemeContent, error) {
	current, err := s.Content(ctx, storeID, themeID, locale)
	if err != nil {
		return ThemeContent{}, err
	}
	known := map[[4]string]bool{}
	for _, f := range current.Fields {
		known[[4]string{f.File, f.Section, f.Block, f.Setting}] = true
	}
	merged := settings.ContentTranslations{}
	for _, f := range current.Fields {
		if f.Value != nil {
			put(merged, f.File, f.Section, f.Block, f.Setting, *f.Value, f.reviewedSource)
		}
	}
	var issues []themeproto.Issue
	seen := map[[4]string]bool{}
	for _, v := range values {
		key := [4]string{v.File, v.Section, v.Block, v.Setting}
		if seen[key] || !contentDigestPattern.MatchString(v.SourceDigest) {
			issues = append(issues, themeproto.Issue{Path: settings.ContentPath(locale), Message: "each setting requires a unique target and the source_digest last read"})
			continue
		}
		seen[key] = true
		if !known[[4]string{v.File, v.Section, v.Block, v.Setting}] {
			issues = append(issues, themeproto.Issue{Path: settings.ContentPath(locale), Message: "not a text setting of this theme: " + v.File + " " + v.Section + " " + v.Block + " " + v.Setting})
			continue
		}
		text := ""
		if v.Value != nil {
			text = *v.Value
		}
		put(merged, v.File, v.Section, v.Block, v.Setting, text, v.SourceDigest)
	}
	if len(issues) > 0 {
		return ThemeContent{}, &InvalidError{Issues: issues}
	}
	change := Change{Path: settings.ContentPath(locale), ExpectedSHA256: version}
	if len(merged) > 0 {
		if change.Content, err = json.MarshalIndent(merged, "", "  "); err != nil {
			return ThemeContent{}, err
		}
	}
	if change.Content == nil && version == "" && len(values) == 0 {
		return current, nil // nothing stored, nothing to clear
	}
	if _, _, err := s.save(ctx, storeID, themeID, []Change{change}, "translation", contentSourceGuard(ctx, values)); err != nil {
		return ThemeContent{}, err
	}
	return s.Content(ctx, storeID, themeID, locale)
}

// put sets one translation; empty text removes it (and empty parents).
func put(t settings.ContentTranslations, file, section, block, setting, text, digest string) {
	if t[file] == nil {
		t[file] = map[string]settings.SectionTranslation{}
	}
	tr := t[file][section]
	if digest != "" && text != "" {
		if tr.SourceDigests == nil {
			tr.SourceDigests = &settings.ContentSourceDigests{}
		}
		if block == "" {
			if tr.SourceDigests.Settings == nil {
				tr.SourceDigests.Settings = map[string]string{}
			}
			tr.SourceDigests.Settings[setting] = digest
		} else {
			if tr.SourceDigests.Blocks == nil {
				tr.SourceDigests.Blocks = map[string]map[string]string{}
			}
			if tr.SourceDigests.Blocks[block] == nil {
				tr.SourceDigests.Blocks[block] = map[string]string{}
			}
			tr.SourceDigests.Blocks[block][setting] = digest
		}
	} else if tr.SourceDigests != nil {
		if block == "" {
			delete(tr.SourceDigests.Settings, setting)
		} else {
			delete(tr.SourceDigests.Blocks[block], setting)
			if len(tr.SourceDigests.Blocks[block]) == 0 {
				delete(tr.SourceDigests.Blocks, block)
			}
		}
		if len(tr.SourceDigests.Settings) == 0 && len(tr.SourceDigests.Blocks) == 0 {
			tr.SourceDigests = nil
		}
	}
	if block == "" {
		if tr.Settings == nil {
			tr.Settings = map[string]string{}
		}
		tr.Settings[setting] = text
		if text == "" {
			delete(tr.Settings, setting)
		}
	} else {
		if tr.Blocks == nil {
			tr.Blocks = map[string]map[string]string{}
		}
		if tr.Blocks[block] == nil {
			tr.Blocks[block] = map[string]string{}
		}
		tr.Blocks[block][setting] = text
		if text == "" {
			delete(tr.Blocks[block], setting)
			if len(tr.Blocks[block]) == 0 {
				delete(tr.Blocks, block)
			}
		}
	}
	if len(tr.Settings) == 0 && len(tr.Blocks) == 0 {
		delete(t[file], section)
		if len(t[file]) == 0 {
			delete(t, file)
		}
		return
	}
	t[file][section] = tr
}

var contentDigestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

func contentSourceGuard(ctx context.Context, values []ContentValue) func(memTheme) error {
	return func(mem memTheme) error {
		items, err := client.Translatable(WorkerContext(ctx), mem)
		if err != nil {
			return err
		}
		sources := map[[4]string]string{}
		for _, f := range items {
			sources[[4]string{f.File, f.Section, f.Block, f.Setting}] = settings.ContentSourceDigest(f.Source)
		}
		var conflicts []FileConflict
		for _, v := range values {
			if v.SourceDigest != "" {
				current := sources[[4]string{v.File, v.Section, v.Block, v.Setting}]
				if current != v.SourceDigest {
					conflicts = append(conflicts, FileConflict{Path: v.File, Expected: v.SourceDigest, Current: current})
				}
			}
		}
		if len(conflicts) > 0 {
			return &ConflictError{Files: conflicts}
		}
		return nil
	}
}

// TranslationReadiness summarizes the workbench's field statuses for a set
// of target locales. Read the live theme documents once for the whole set.
func (s *Service) TranslationReadiness(ctx context.Context, store, themeID uuid.UUID, locales []string) (map[string]string, error) {
	th, docs, err := s.Documents(ctx, store, themeID)
	if err != nil {
		return nil, err
	}
	states := make(map[string]string, len(locales))
	if th.Role != "main" {
		return states, nil
	}
	mem, versions := translationDocuments(docs)
	items, err := client.Translatable(WorkerContext(ctx), mem)
	if err != nil {
		return nil, err
	}
	for _, locale := range locales {
		content, err := localeContent(themeID, locale, versions[settings.ContentPath(locale)], mem, items)
		if err != nil {
			continue
		}
		states[locale] = "ok"
		for _, field := range content.Fields {
			if strings.TrimSpace(field.Source) != "" && field.Status != "current" {
				states[locale] = "warning"
				break
			}
		}
	}
	return states, nil
}

// LocaleDocuments exposes a read-only reader over the selected revision's
// locale files, including when those documents came from object storage.
func LocaleDocuments(docs []Document) themeproto.Reader {
	m := memTheme{docs: map[string][]byte{}}
	for _, d := range docs {
		if strings.HasPrefix(d.Path, "locales/") {
			m.docs[d.Path] = d.Content
		}
	}
	return m
}
