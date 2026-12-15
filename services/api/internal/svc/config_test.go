package svc

import (
	"strings"
	"testing"
)

// configEnv is the smallest environment NewConfig accepts in every APP_ENV.
func configEnv(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"POSTGRES_DSN": "postgres://localhost/projectw_test", "ASSETS_DIR": t.TempDir(), "SEALING_KEY": "k",
		"STOREFRONT_SEALING_PUBLIC_KEY": "p", "PREVIEW_ORIGIN": "https://{token}.preview.example",
		"STOREFRONT_ORIGIN": "https://{handle}.shops.example", "ASSETS_BASE_URL": "https://assets.example",
		"OPS_HOST": "ops.example", "FUNCTIONS_ARTIFACT_DIR": "",
	} {
		t.Setenv(k, v)
	}
}

// APP_ENV is required and only development, test and production exist: a missing or misspelled value
// would otherwise quietly drop the protections every other environment gets.
func TestConfigRequiresKnownAppEnv(t *testing.T) {
	configEnv(t)
	for _, tc := range []struct {
		env    string
		valid  bool
		secure bool
	}{
		{"development", true, false},
		{"test", true, true},
		{"production", true, true},
		{"", false, false},
		{"staging", false, false},
		{"prod", false, false},
		{"Production", false, false},
	} {
		t.Setenv("APP_ENV", tc.env)
		cfg, err := NewConfig()
		if (err == nil) != tc.valid {
			t.Errorf("APP_ENV=%q: %v", tc.env, err)
			continue
		}
		if err != nil {
			if !strings.Contains(err.Error(), "APP_ENV") {
				t.Errorf("APP_ENV=%q: the error does not name APP_ENV: %v", tc.env, err)
			}
			continue
		}
		if cfg.Environment != tc.env || cfg.SecureCookies != tc.secure {
			t.Errorf("APP_ENV=%q: environment %q, secure cookies %v", tc.env, cfg.Environment, cfg.SecureCookies)
		}
	}
}

// The Google and Meta push channels are deleted: their variables, left over in a deployment, are
// ignored (even half-set or malformed), and META_GRAPH_VERSION is still validated.
func TestLeftoverPushVariablesAreIgnored(t *testing.T) {
	configEnv(t)
	for _, name := range []string{"GOOGLE_OAUTH_CLIENT_ID", "GOOGLE_OAUTH_CLIENT_SECRET", "META_APP_ID", "META_LOGIN_CONFIG_ID"} {
		t.Setenv(name, "leftover")
	}
	t.Setenv("GOOGLE_OAUTH_REDIRECT_URI", "http://not-https.example/elsewhere")
	t.Setenv("META_REDIRECT_URI", "https://admin.example/other?x=1")
	t.Setenv("APP_ENV", "production")
	t.Setenv("OPS_HOST", "ops.example")
	if _, err := NewConfig(); err != nil {
		t.Fatalf("leftover push variables refused: %v", err)
	}
	t.Setenv("META_GRAPH_VERSION", "v27.0")
	if cfg, err := NewConfig(); err != nil || cfg.MetaGraphVersion != "v27.0" {
		t.Fatalf("graph version: %q %v", cfg.MetaGraphVersion, err)
	}
	t.Setenv("META_GRAPH_VERSION", "27")
	if _, err := NewConfig(); err == nil {
		t.Error("malformed META_GRAPH_VERSION accepted")
	}
}

func TestFeedsDefaultToShopHost(t *testing.T) {
	configEnv(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("FEEDS_PUBLIC_ORIGIN", "")
	t.Setenv("SHOP_HOST", "shop.test")
	cfg, err := NewConfig()
	if err != nil || cfg.FeedsPublicOrigin != "https://shop.test" {
		t.Fatalf("origin=%q error=%v", cfg.FeedsPublicOrigin, err)
	}
}

func TestConfigRejectsAmbiguousPreview(t *testing.T) {
	configEnv(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("PREVIEW_ORIGIN", "https://preview.example")
	t.Setenv("PREVIEW_DOMAIN", "preview.example")
	if _, err := NewConfig(); err == nil || !strings.Contains(err.Error(), "PREVIEW_ORIGIN") {
		t.Fatalf("preview pattern accepted: %v", err)
	}
}

func TestLoopbackCookies(t *testing.T) {
	configEnv(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("PUBLIC_SCHEME", "http")
	t.Setenv("MERQA_STOREFRONT_HOSTS", "localhost")
	t.Setenv("ADMIN_ORIGIN", "http://127.0.0.1:8080")
	for _, host := range []string{"127.0.0.1", "admin.test", "127.0.0.1,admin.test"} {
		t.Setenv("MERQA_ADMIN_HOSTS", host)
		cfg, err := NewConfig()
		if err != nil || cfg.SecureCookies != (host != "127.0.0.1") {
			t.Fatal(host, cfg.SecureCookies, err)
		}
	}
}

func TestCatalogConfiguration(t *testing.T) {
	configEnv(t)
	t.Setenv("APP_ENV", "test")
	for _, mode := range []string{"", "mirror", "primary"} {
		t.Setenv("THEME_OBJECT_MODE", mode)
		for _, tc := range []struct {
			url, flag string
			want      bool
		}{
			{"", "", false}, {"", "true", false}, {"https://example.com/directory", "", true}, {"https://example.com/directory", "true", true}, {"https://example.com/directory", "false", false},
		} {
			t.Setenv("MERQA_APP_DIRECTORY_URL", tc.url)
			t.Setenv("THEME_CATALOG_ENABLED", tc.flag)
			cfg, err := NewConfig()
			if err != nil || cfg.CatalogEnabled != tc.want {
				t.Errorf("mode %q %+v: enabled=%t err=%v", mode, tc, cfg.CatalogEnabled, err)
			}
		}
	}
}

func TestFixedPreviewOrigin(t *testing.T) {
	configEnv(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("PREVIEW_ORIGIN", "https://shop.example:9443")
	if _, err := NewConfig(); err != nil {
		t.Fatal(err)
	}
}
