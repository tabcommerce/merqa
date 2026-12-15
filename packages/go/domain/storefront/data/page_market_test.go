package data

import (
	"reflect"
	"strings"
	"testing"
)

// Market theme customizations are theme files now; page data no longer
// carries Woo-side theme settings (packages/contracts/theme-market-overrides.md).
func TestShopHasNoThemeSettings(t *testing.T) {
	shop := reflect.TypeOf(Shop{})
	for i := range shop.NumField() {
		if tag := shop.Field(i).Tag.Get("json"); strings.HasPrefix(tag, "theme_settings") {
			t.Fatalf("Shop.%s still decodes theme_settings", shop.Field(i).Name)
		}
	}
}
