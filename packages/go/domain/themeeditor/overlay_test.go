package themeeditor_test

import (
	"errors"
	"strings"
	"testing"

	"tabcommerce.io/domain/themeeditor"
	"tabcommerce.io/themeproto/settings"
)

func issuePaths(err error) []string {
	var overlay *themeeditor.OverlayError
	if !errors.As(err, &overlay) {
		return nil
	}
	out := []string{}
	for _, i := range overlay.Issues {
		out = append(out, i.Path)
	}
	return out
}

// Only the documents the editor changes may be overlaid, within limits, and
// each must parse; a session's sequence only increases.
func TestOverlayValidation(t *testing.T) {
	valid := map[string]string{
		"templates/index.json":       `{"sections":{},"order":[]}`,
		"sections/header-group.json": `{"type":"header","name":"Header","sections":{},"order":[]}`,
		"config/settings_data.json":  `{"current":{},"use_theme_checkout":true,"theme_layout":"cards"}`,
		settings.CheckoutLayoutPath:  `{"branding":{"colors":{"accent":"#111111"}}}`,
	}
	if err := themeeditor.ValidateOverlay(valid); err != nil {
		t.Fatalf("valid overlay refused: %v", err)
	}
	for name, files := range map[string]map[string]string{
		"liquid":                  {"snippets/x.liquid": "{{ x }}"},
		"section liquid":          {"sections/hero.liquid": "<p>"},
		"asset":                   {"assets/a.json": "{}"},
		"traversal":               {"templates/../config/x.json": "{}"},
		"settings schema":         {"config/settings_schema.json": "[]"},
		"bad template":            {"templates/index.json": `{"sections":`},
		"bad settings data":       {"config/settings_data.json": `[`},
		"invalid checkout switch": {themeeditor.SettingsDataPath: `{"current":{},"use_theme_checkout":"false"}`},
		"bad checkout":            {settings.CheckoutLayoutPath: `{"layout":"three_columns"}`},
		"oversized document":      {"templates/index.json": `{"sections":{},"order":[]}` + strings.Repeat(" ", themeeditor.MaxOverlayFileBytes)},
	} {
		err := themeeditor.ValidateOverlay(files)
		paths := issuePaths(err)
		if len(paths) != 1 {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for p := range files {
			if paths[0] != p {
				t.Errorf("%s: issue on %q, want %q", name, paths[0], p)
			}
		}
	}
	many := map[string]string{}
	for i := 0; i <= themeeditor.MaxOverlayFiles; i++ {
		many["templates/t"+strings.Repeat("x", i)+".json"] = `{"sections":{},"order":[]}`
	}
	if paths := issuePaths(themeeditor.ValidateOverlay(many)); len(paths) != 1 || paths[0] != "" {
		t.Errorf("too many files: %v", paths)
	}
	big := map[string]string{}
	for i := 0; i < 5; i++ {
		big["templates/b"+strings.Repeat("x", i)+".json"] = `{"sections":{},"order":[]}` + strings.Repeat(" ", themeeditor.MaxOverlayFileBytes-100)
	}
	if paths := issuePaths(themeeditor.ValidateOverlay(big)); len(paths) != 1 || paths[0] != "" {
		t.Errorf("too many bytes: %v", paths)
	}

	// An in-memory overlay (the CLI's) applies only increasing sequences
	// and never takes an invalid update.
	var o themeeditor.Overlay
	if seq, files := o.Snapshot(); seq != 0 || len(files) != 0 {
		t.Fatalf("empty overlay %d %v", seq, files)
	}
	if seq, err := o.Update(2, valid); err != nil || seq != 2 {
		t.Fatalf("update: %d %v", seq, err)
	}
	if seq, err := o.Update(2, map[string]string{}); !errors.Is(err, themeeditor.ErrStaleSequence) || seq != 2 {
		t.Fatalf("repeated sequence: %d %v", seq, err)
	}
	if seq, err := o.Update(1, map[string]string{}); !errors.Is(err, themeeditor.ErrStaleSequence) || seq != 2 {
		t.Fatalf("older sequence: %d %v", seq, err)
	}
	if _, err := o.Update(3, map[string]string{"snippets/x.liquid": ""}); issuePaths(err) == nil {
		t.Fatalf("invalid update applied: %v", err)
	}
	seq, files := o.Snapshot()
	if seq != 2 || len(files) != len(valid) {
		t.Fatalf("snapshot after refused updates: %d %v", seq, files)
	}
	files["templates/index.json"] = "mutated"
	if _, again := o.Snapshot(); again["templates/index.json"] != valid["templates/index.json"] {
		t.Fatal("snapshot shares the overlay's map")
	}
	o.Reset()
	if seq, files := o.Snapshot(); seq != 2 || len(files) != 0 {
		t.Fatalf("reset keeps the sequence and drops the files: %d %v", seq, files)
	}
}
