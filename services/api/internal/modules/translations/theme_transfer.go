package translations

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/themes"
)

func themeKey(f themes.ContentField) string {
	b, _ := json.Marshal([4]string{f.File, f.Section, f.Block, f.Setting})
	return string(b)
}
func (s *Service) ExportTheme(ctx context.Context, store, id uuid.UUID, locale string) (Export, error) {
	content, err := s.deps.Themes.Content(ctx, store, id, locale)
	if err != nil {
		return Export{}, err
	}
	rows := []CSVRow{}
	for _, f := range content.Fields {
		value := ""
		if f.Value != nil {
			value = *f.Value
		}
		rows = append(rows, CSVRow{"theme", id.String(), locale, themeKey(f), f.Source, sourceDigest(f.Source), value, content.Version, "set"})
	}
	csv, err := EncodeCSV(rows)
	if len(csv) > MaxCSVBytes || len(rows) > 1000 {
		return Export{}, invalid("The theme export exceeds 1000 fields or 2 MiB.")
	}
	return Export{CSV: csv, Resources: 1}, err
}
func (s *Service) TransferTheme(ctx context.Context, a audit.Actor, id uuid.UUID, locale, body, mode string, apply bool) (TransferResults, error) {
	rows, err := DecodeCSV(body)
	if err != nil {
		return TransferResults{}, err
	}
	if mode != "fill_missing" && mode != "overwrite" {
		return TransferResults{}, invalid("Choose fill missing or overwrite.")
	}
	for _, r := range rows {
		if r.ObjectType != "theme" || r.ObjectID != id.String() || r.Locale != locale {
			return TransferResults{}, invalid("The file must match this theme and language.")
		}
		if r.Version != rows[0].Version {
			return TransferResults{}, invalid("Theme rows have different versions.")
		}
		if r.Action == "clear" && mode != "overwrite" {
			return TransferResults{}, invalid("Explicit clearing requires overwrite mode.")
		}
	}
	content, err := s.deps.Themes.Content(ctx, a.StoreID, id, locale)
	if err != nil {
		return TransferResults{}, err
	}
	known := map[string]themes.ContentField{}
	for _, f := range content.Fields {
		known[themeKey(f)] = f
	}
	result := TransferResult{ObjectType: "theme", Locale: locale, Status: "ready", Changes: []TransferChange{}}
	finish := func(status, message string) (TransferResults, error) {
		result.Status = status
		result.Message = message
		return TransferResults{Items: []TransferResult{result}}, nil
	}
	values := []themes.ContentValue{}
	for _, r := range rows {
		if r.Action == "set" && strings.TrimSpace(r.Translation) == "" {
			continue
		}
		f, ok := known[r.Field]
		if !ok || sourceDigest(f.Source) != r.SourceDigest {
			return finish("conflict", "The original changed or the setting was removed. Export again.")
		}
		var value *string
		if r.Action == "set" {
			v := r.Translation
			value = &v
		}
		if (mode == "fill_missing" && f.Value != nil) || (value == nil && f.Value == nil) || (value != nil && f.Value != nil && *value == *f.Value && f.Status == "current") {
			continue
		}
		values = append(values, themes.ContentValue{File: f.File, Section: f.Section, Block: f.Block, Setting: f.Setting, Value: value, SourceDigest: r.SourceDigest})
		result.Changes = append(result.Changes, TransferChange{Field: r.Field, Source: f.Source, Value: value})
	}
	if len(values) == 0 {
		return finish("skipped", "No changes needed.")
	}
	if content.Version != rows[0].Version {
		return finish("conflict", "The translation changed. Export again and review.")
	}
	if !apply {
		return finish("ready", "")
	}
	_, err = s.deps.Themes.SaveContent(themes.WithActor(ctx, a.UserID), a.StoreID, id, locale, content.Version, values)
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "theme.translation_import", ResourceType: "theme", ResourceID: id.String(), Request: map[string]any{"locale": locale, "fields": len(values)}}, err)
	if err != nil {
		if errors.As(err, new(*themes.ConflictError)) {
			return finish("conflict", "The original or translation changed. Export again.")
		}
		if errors.As(err, new(*themes.InvalidError)) {
			return finish("error", "The translated theme content is invalid. Check field values.")
		}
		return TransferResults{}, err
	}
	return finish("applied", "")
}
