package pages

import (
	"context"
	"testing"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/rendertest"
)

type cachedReader struct {
	themeproto.Reader
	themeproto.MemoStore
}

// The checkout and platform pages take the theme's logo (Logo and favicon,
// like Horizon's), at a width for its desktop height; a header section's own
// logo setting is not read.
func TestHeaderLogoIsTheThemeSetting(t *testing.T) {
	header := []byte(`{"type":"header","name":"Header","sections":{"header":{"type":"header","settings":{"logo":{"kind":"image","id":"77"},"logo_width":140}}},"order":["header"]}`)
	schema := []byte(`[{"name":"theme_info","theme_name":"T","theme_version":"1.0.0","theme_author":"A"},{"name":"Logo and favicon","settings":[{"type":"image_picker","id":"logo","label":"Default logo"},{"type":"range","id":"logo_height","label":"Desktop height","min":12,"max":100,"step":1,"default":36}]}]`)
	read := func(data string) themeproto.Reader {
		return themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: map[string][]byte{
			"sections/header-group.json":  header,
			"config/settings_schema.json": schema,
			"config/settings_data.json":   []byte(data),
		}}
	}
	if ref, width := headerLogo(context.Background(), read(`{"current":{"logo":{"kind":"image","id":"91"},"logo_height":45}}`)); ref == nil || ref.ID != "91" || width != 150 {
		t.Fatalf("theme logo: %+v at %d, want image 91 at 150", ref, width)
	}
	if ref, width := headerLogo(context.Background(), read(`{"current":{"logo":{"kind":"image","id":"91"}}}`)); ref == nil || ref.ID != "91" || width != 120 {
		t.Fatalf("theme logo at the default height: %+v at %d, want image 91 at 120", ref, width)
	}
	if ref, width := headerLogo(context.Background(), read(`{"current":{}}`)); ref != nil || width != 0 {
		t.Fatalf("header section logo read: %+v at %d", ref, width)
	}
}

// Base sets the logo's height on its Header section, so the checkout width
// follows that section's value or default, even with a stale Theme settings
// value left from an older Base; a theme whose header declares no height
// (Horizon's Logo and favicon) still sizes it from Theme settings.
func TestHeaderLogoWidthFollowsTheHeaderSection(t *testing.T) {
	ctx := client.WithExecutor(t.Context(), rendertest.New(t).Run)

	schema := []byte(`[{"name":"theme_info","theme_name":"T","theme_version":"1.0.0","theme_author":"A"},{"name":"Logo and favicon","settings":[{"type":"image_picker","id":"logo","label":"Default logo"},{"type":"range","id":"logo_height","label":"Desktop height","min":12,"max":100,"step":1,"default":36}]}]`)
	base := `{% schema %}{"name":"Header","settings":[{"type":"range","id":"logo_height","label":"Desktop height","min":12,"max":100,"step":1,"default":48}]}{% endschema %}`
	horizon := `{% schema %}{"name":"Header","settings":[{"type":"checkbox","id":"sticky","label":"Sticky","default":true}]}{% endschema %}`
	read := func(section, header, data string) themeproto.Reader {
		return themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: map[string][]byte{
			"sections/header.liquid":      []byte(section),
			"sections/header-group.json":  []byte(`{"type":"header","name":"Header","sections":{"top":{"type":"announcement-bar","settings":{"logo_height":90}},"h":{"type":"header","settings":` + header + `}},"order":["top","h"]}`),
			"config/settings_schema.json": schema,
			"config/settings_data.json":   []byte(data),
		}}
	}
	logo := `"logo":{"kind":"image","id":"91"}`
	for _, c := range []struct {
		name, section, header, data string
		want                        int
	}{
		{"header section", base, `{"logo_height":45}`, `{"current":{` + logo + `}}`, 150},
		{"header section over a stale theme value", base, `{"logo_height":60}`, `{"current":{` + logo + `,"logo_height":45}}`, 200},
		{"header section default over a stale theme value", base, `{}`, `{"current":{` + logo + `,"logo_height":45}}`, 160},
		{"header section out of range", base, `{"logo_height":400}`, `{"current":{` + logo + `}}`, 120},
		{"theme setting", horizon, `{}`, `{"current":{` + logo + `,"logo_height":45}}`, 150},
		{"theme setting default", horizon, `{}`, `{"current":{` + logo + `}}`, 120},
		{"no header section file", "", `{"logo_height":60}`, `{"current":{` + logo + `,"logo_height":45}}`, 150},
	} {
		reader := &cachedReader{Reader: read(c.section, c.header, c.data)}
		headerSchema(ctx, reader, true)
		if ref, width := headerLogo(t.Context(), reader); ref == nil || ref.ID != "91" || width != c.want {
			t.Errorf("%s: %+v at %d, want image 91 at %d", c.name, ref, width, c.want)
		}
	}
}
