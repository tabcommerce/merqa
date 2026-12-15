package themes

import "testing"

// The documents the editor writes are customizations in a theme update, so a
// starter update keeps the merchant's; everything else is code.
func TestIsCustomizationCoversEditorDocuments(t *testing.T) {
	for _, p := range []string{"templates/index.json", "sections/header-group.json", "config/settings_data.json", "config/checkout.json", "config/accounts.json", "config/content.en.json"} {
		if !isCustomization(p) {
			t.Errorf("%s should be a customization", p)
		}
	}
	for _, p := range []string{"config/settings_schema.json", "sections/header.liquid", "assets/theme.css"} {
		if isCustomization(p) {
			t.Errorf("%s should be code", p)
		}
	}
}
