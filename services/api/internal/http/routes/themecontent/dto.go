package themecontent

import (
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/themes"
)

type ContentField struct {
	File         string  `json:"file"`
	Section      string  `json:"section"`
	Block        string  `json:"block"`
	Setting      string  `json:"setting"`
	Label        string  `json:"label"`
	HTML         bool    `json:"html"`
	Source       string  `json:"source"`
	SourceDigest string  `json:"source_digest" pattern:"^[a-f0-9]{64}$" doc:"Current original text hash; send this when saving or confirming"`
	Status       string  `json:"status" enum:"missing,unverified,current,outdated"`
	Value        *string `json:"value"`
}
type ThemeContent struct {
	ThemeID uuid.UUID      `json:"theme_id"`
	Locale  string         `json:"locale"`
	Version string         `json:"version"`
	Fields  []ContentField `json:"fields"`
}
type ContentValue struct {
	SourceDigest string  `json:"source_digest" pattern:"^[a-f0-9]{64}$" doc:"Original text hash last read; required for changes, confirmations and clearing"`
	File         string  `json:"file" maxLength:"200"`
	Section      string  `json:"section" maxLength:"100"`
	Block        string  `json:"block,omitempty" maxLength:"100"`
	Setting      string  `json:"setting" maxLength:"100"`
	Value        *string `json:"value" maxLength:"20000"`
}

func contentDTO(c themes.ThemeContent) ThemeContent {
	out := ThemeContent{ThemeID: c.ThemeID, Locale: c.Locale, Version: c.Version, Fields: make([]ContentField, 0, len(c.Fields))}
	for _, f := range c.Fields {
		out.Fields = append(out.Fields, ContentField{File: f.File, Section: f.Section, Block: f.Block, Setting: f.Setting, Label: f.Label, HTML: f.HTML, Source: f.Source, SourceDigest: f.SourceDigest, Status: f.Status, Value: f.Value})
	}
	return out
}
func contentValues(values []ContentValue) []themes.ContentValue {
	out := make([]themes.ContentValue, 0, len(values))
	for _, v := range values {
		out = append(out, themes.ContentValue{File: v.File, Section: v.Section, Block: v.Block, Setting: v.Setting, SourceDigest: v.SourceDigest, Value: v.Value})
	}
	return out
}
