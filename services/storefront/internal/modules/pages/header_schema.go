package pages

import (
	"context"
	"encoding/json"
	"errors"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/refs"
	"tabcommerce.io/themeproto/settings"
)

type logoSetting struct {
	declared bool
	height   any
}

// Only public theme renders populate the schema default. Trusted pages can
// read a previous result even when no render executor is available.
func headerSchema(ctx context.Context, reader themeproto.Reader, populate bool) (logoSetting, bool) {
	memo, ok := reader.(themeproto.Memoizer)
	if !ok {
		return logoSetting{}, false
	}
	raw, err := memo.Memo("storefront/header-logo", func() (any, error) {
		if !populate {
			return nil, errors.New("header schema not cached")
		}
		if exists, err := reader.ThemeFileExists(ctx, "sections/header.liquid"); err != nil || !exists {
			return logoSetting{}, err
		}
		global, err := settings.LoadSettings(ctx, reader)
		if err != nil {
			return nil, err
		}
		if logo, ok := refs.ParseRef(global["logo"]); !ok || logo.Kind != refs.KindImage {
			return logoSetting{}, nil
		}
		schemas, err := client.Schemas(ctx, reader)
		if err != nil {
			return nil, err
		}
		var schema struct {
			Settings []struct {
				ID      string
				Default any
			}
		}
		if body := schemas["sections/header.liquid"].JSON; len(body) > 0 {
			if err := json.Unmarshal(body, &schema); err != nil {
				return nil, err
			}
		}
		for _, field := range schema.Settings {
			if field.ID == "logo_height" {
				return logoSetting{true, field.Default}, nil
			}
		}
		return logoSetting{}, nil
	})
	if err != nil {
		return logoSetting{}, false
	}
	return raw.(logoSetting), true
}
