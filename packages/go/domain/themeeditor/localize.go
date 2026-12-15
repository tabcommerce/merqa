package themeeditor

import (
	themesettings "tabcommerce.io/themeproto/settings"
)

// localize resolves every "t:" schema string of the context in one language
// (themesettings.SchemaText), so the editor and every other reader get plain text.
func localize(c *Context, words map[string]string) {
	text := func(s *string) { *s = themesettings.SchemaText(*s, words) }
	for i := range c.SectionGroups {
		text(&c.SectionGroups[i].Label)
	}
	for k, s := range c.SectionSchemas {
		text(&s.Name)
		localizeSettings(s.Settings, words)
		for i := range s.Blocks {
			localizeBlock(&s.Blocks[i], words)
		}
		localizePresets(s.Presets, words)
		c.SectionSchemas[k] = s
	}
	for k, b := range c.BlockSchemas {
		localizeBlock(&b, words)
		c.BlockSchemas[k] = b
	}
	for i := range c.SettingsSchema {
		text(&c.SettingsSchema[i].Name)
		localizeSettings(c.SettingsSchema[i].Settings, words)
	}
}

func localizeBlock(b *BlockSchema, words map[string]string) {
	b.Name = themesettings.SchemaText(b.Name, words)
	localizeSettings(b.Settings, words)
	localizePresets(b.Presets, words)
}

func localizePresets(presets []Preset, words map[string]string) {
	for i := range presets {
		presets[i].Name = themesettings.SchemaText(presets[i].Name, words)
		presets[i].Category = themesettings.SchemaText(presets[i].Category, words)
	}
}

func localizeSettings(settings []Setting, words map[string]string) {
	for i := range settings {
		s := &settings[i]
		for _, field := range []*string{&s.Label, &s.Info, &s.Placeholder, &s.Unit, &s.Content} {
			*field = themesettings.SchemaText(*field, words)
		}
		for j := range s.Options {
			s.Options[j].Label = themesettings.SchemaText(s.Options[j].Label, words)
		}
		localizeSettings(s.Definition, words)
	}
}
