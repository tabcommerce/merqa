package settings

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"tabcommerce.io/themeproto"
)

// Merchant-entered theme text (a section heading, an announcement) is
// translated per language in config/content.<locale>.json: template or
// section-group file → section id → setting overrides, block overrides by
// block id. Only string values apply; the source file is never changed.
//
//	{"templates/product.json": {"related": {"settings": {"heading": "Vous aimerez aussi"},
//	                                         "blocks": {"b1": {"label": "Nouveau"}}}}}
type ContentTranslations map[string]map[string]SectionTranslation

type ContentSourceDigests struct {
	Settings map[string]string            `json:"settings,omitempty"`
	Blocks   map[string]map[string]string `json:"blocks,omitempty"`
}

// ContentSourceDigest identifies the source reviewed by a translator.
func ContentSourceDigest(source string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.ReplaceAll(source, "\r\n", "\n"))))
}

type SectionTranslation struct {
	SourceDigests *ContentSourceDigests        `json:"source_digests,omitempty"`
	Settings      map[string]string            `json:"settings,omitempty"`
	Blocks        map[string]map[string]string `json:"blocks,omitempty"`
}

// TranslatableTypes are the setting types whose text is translated.
var TranslatableTypes = map[string]bool{"text": true, "textarea": true, "richtext": true, "inline_richtext": true}

var sourceDigestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

var ContentFileName = regexp.MustCompile(`^content\.[a-z]{2,3}(_[A-Z]{2})?\.json$`)

// ContentPath is the content translation file of a WordPress locale.
func ContentPath(locale string) string { return "config/content." + locale + ".json" }

// ParseContentTranslations reads a content translation file; any value that
// is not a string is an error.
func ParseContentTranslations(body []byte) (ContentTranslations, error) {
	var out ContentTranslations
	dec := json.NewDecoder(strings.NewReader(string(themeproto.StripJSONComments(body))))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("content translations are file → section → {settings, blocks} of text: %w", err)
	}
	for file, sections := range out {
		if !strings.HasPrefix(file, "templates/") && !strings.HasPrefix(file, "sections/") || !strings.HasSuffix(file, ".json") {
			return nil, fmt.Errorf("content translations name a JSON template or section group, not %q", file)
		}
		for _, tr := range sections {
			if tr.SourceDigests == nil {
				continue
			}
			check := func(digests, values map[string]string) error {
				for setting, digest := range digests {
					if !sourceDigestPattern.MatchString(digest) || values[setting] == "" {
						return fmt.Errorf("source digest for %s must be SHA-256 of a nonempty translation's source", setting)
					}
				}
				return nil
			}
			if err := check(tr.SourceDigests.Settings, tr.Settings); err != nil {
				return nil, err
			}
			for block, digests := range tr.SourceDigests.Blocks {
				if err := check(digests, tr.Blocks[block]); err != nil {
					return nil, err
				}
			}
		}
	}
	return out, nil
}

// LoadContentTranslations reads the locale's file; a theme without one has none.
func LoadContentTranslations(ctx context.Context, reader themeproto.Reader, locale string) (ContentTranslations, error) {
	if locale == "" {
		return nil, nil
	}
	body, err := reader.GetThemeFile(ctx, ContentPath(locale))
	if errors.Is(err, themeproto.ErrThemeFileNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseContentTranslations(body)
}

// ContentItem is one translatable text setting of a theme.
type ContentItem struct {
	File    string // templates/product.json or sections/header-group.json
	Section string // section id in that file
	Block   string // block id, "" for a section setting
	Setting string
	Type    string
	Label   string // "Section name › Block name › Setting label"
	Source  string // the value the merchant set, else the schema default
}

type ContentField struct {
	ID      string      `json:"id"`
	Type    string      `json:"type"`
	Label   string      `json:"label"`
	Default interface{} `json:"default"`
	// Value constraints (setting_values.go). Kept untyped so a malformed
	// constraint never stops the rest of the schema from decoding.
	Options    interface{}     `json:"options"`
	Min        interface{}     `json:"min"`
	Max        interface{}     `json:"max"`
	Step       interface{}     `json:"step"`
	Definition json.RawMessage `json:"definition"`
}

func BlockKey(parent, id string, static bool) string {
	if static {
		return parent + "/" + id
	}
	return id
}
