package svc

import (
	"strings"
	"testing"
)

// Deployments set variables this build no longer reads (CHECKOUT_SKIN_PUSH,
// which switched the retired native checkout skin, stays in the demo host's
// and the regions' environment until they are cleaned): the Storefront starts
// whatever their value.
func TestConfigIgnoresRetiredVariables(t *testing.T) {
	for k, v := range map[string]string{"POSTGRES_DSN": "postgres://x", "SEALING_KEY": "k", "ASSETS_BASE_URL": "http://a", "PREVIEW_DOMAIN": "p", "ADMIN_ORIGIN": "http://o", "APP_ENV": "development"} {
		t.Setenv(k, v)
	}
	for _, value := range []string{"true", "false", "off"} {
		t.Setenv("CHECKOUT_SKIN_PUSH", value)
		if _, err := NewConfig(); err != nil {
			t.Errorf("CHECKOUT_SKIN_PUSH=%q: %v", value, err)
		}
	}
}

// APP_ENV is required and only development, test and production exist: a missing or misspelled value
// would otherwise quietly turn off the Edge guard, the Bridge client's public-address check and the
// render sandbox.
func TestConfigRequiresKnownAppEnv(t *testing.T) {
	for k, v := range map[string]string{"POSTGRES_DSN": "postgres://x", "SEALING_KEY": "k", "ASSETS_BASE_URL": "http://a", "PREVIEW_DOMAIN": "p", "ADMIN_ORIGIN": "http://o"} {
		t.Setenv(k, v)
	}
	for _, tc := range []struct {
		env   string
		valid bool
	}{{"development", true}, {"test", true}, {"production", true}, {"", false}, {"staging", false}, {"prod", false}, {" Production", false}} {
		t.Setenv("APP_ENV", tc.env)
		cfg, err := NewConfig()
		if (err == nil) != tc.valid || (err != nil && !strings.Contains(err.Error(), "APP_ENV")) || (err == nil && cfg.Environment != tc.env) {
			t.Errorf("APP_ENV=%q: %q, %v", tc.env, cfg.Environment, err)
		}
	}
}
