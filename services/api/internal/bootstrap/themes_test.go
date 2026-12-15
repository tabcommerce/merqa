package bootstrap

import (
	"reflect"
	"testing"

	"tabcommerce.io/api/internal/modules"
)

func TestEEEnablesThemeMarketOverrides(t *testing.T) {
	registered := false
	for _, configure := range composition.Configure {
		if reflect.ValueOf(configure).Pointer() == reflect.ValueOf(enableThemeMarketOverrides).Pointer() {
			registered = true
		}
	}
	options := modules.Options{}
	enableThemeMarketOverrides(nil, &options)
	if !registered || !options.ThemeMarketOverrides {
		t.Fatalf("EE registration: registered=%v enabled=%v", registered, options.ThemeMarketOverrides)
	}
}
