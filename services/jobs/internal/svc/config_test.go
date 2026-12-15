package svc

import (
	"strings"
	"testing"
)

// APP_ENV is required and only development, test and production exist: a missing or misspelled value
// would otherwise quietly open merchant and app calls to private addresses.
func TestConfigRequiresKnownAppEnv(t *testing.T) {
	for k, v := range map[string]string{"POSTGRES_DSN": "postgres://localhost/projectw_test", "SEALING_KEY": "k", "ADMIN_ORIGIN": "", "FUNCTIONS_ARTIFACT_DIR": ""} {
		t.Setenv(k, v)
	}
	for _, tc := range []struct {
		env   string
		valid bool
	}{{"development", true}, {"test", true}, {"production", true}, {"", false}, {"staging", false}, {"prod", false}, {"PRODUCTION", false}} {
		t.Setenv("APP_ENV", tc.env)
		cfg, err := NewConfig()
		if (err == nil) != tc.valid || (err != nil && !strings.Contains(err.Error(), "APP_ENV")) || (err == nil && cfg.Environment != tc.env) {
			t.Errorf("APP_ENV=%q: %q, %v", tc.env, cfg.Environment, err)
		}
	}
}

// JOB-21/JOB-13: the pool size and per-store concurrency are explicit and bounded.
func TestPoolSizeAndStoreConcurrencyAreConfigurable(t *testing.T) {
	for k, v := range map[string]string{"POSTGRES_DSN": "postgres://localhost/projectw_test", "SEALING_KEY": "k", "ADMIN_ORIGIN": "", "FUNCTIONS_ARTIFACT_DIR": "",
		"APP_ENV": "test", "POSTGRES_MAX_CONNS": "", "JOB_STORE_CONCURRENCY": ""} {
		t.Setenv(k, v)
	}
	cfg, err := NewConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Postgres.MaxConns != 4 || cfg.StoreConcurrency != 1 {
		t.Fatalf("defaults: pool %d, store concurrency %d", cfg.Postgres.MaxConns, cfg.StoreConcurrency)
	}
	for pool, want := range map[string]int{"2": 1, "8": 2, "64": 16, "500": 64} {
		t.Setenv("POSTGRES_MAX_CONNS", pool)
		cfg, err = NewConfig()
		if err != nil || cfg.StoreConcurrency != want {
			t.Fatalf("pool %s: concurrency %d, want %d: %v", pool, cfg.StoreConcurrency, want, err)
		}
	}
	t.Setenv("POSTGRES_MAX_CONNS", " 64 ")
	t.Setenv("JOB_STORE_CONCURRENCY", "16")
	if cfg, err = NewConfig(); err != nil || cfg.Postgres.MaxConns != 64 || cfg.StoreConcurrency != 16 {
		t.Fatalf("configured: %d %d %v", cfg.Postgres.MaxConns, cfg.StoreConcurrency, err)
	}
	for key, bad := range map[string][]string{"POSTGRES_MAX_CONNS": {"1", "1000", "x"}, "JOB_STORE_CONCURRENCY": {"0", "65", "many"}} {
		for _, value := range bad {
			t.Setenv("POSTGRES_MAX_CONNS", "")
			t.Setenv("JOB_STORE_CONCURRENCY", "")
			t.Setenv(key, value)
			if _, err := NewConfig(); err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("%s=%q accepted: %v", key, value, err)
			}
		}
	}
	t.Setenv("POSTGRES_MAX_CONNS", "16")
	t.Setenv("JOB_STORE_CONCURRENCY", "16")
	if _, err := NewConfig(); err == nil {
		t.Error("store concurrency that would take the whole pool was accepted")
	}
}

// s6-real-edge F3: EXIT_R2_* without EXIT_STAGING_DIR made every start fail (a restart loop under Compose).
// The staging directory now defaults to exit-staging beside ASSETS_DIR; only a setup with neither fails, once.
func TestExitStagingDirDefaultsBesideTheAssets(t *testing.T) {
	for k, v := range map[string]string{"POSTGRES_DSN": "postgres://localhost/projectw_test", "SEALING_KEY": "k", "ADMIN_ORIGIN": "", "FUNCTIONS_ARTIFACT_DIR": "",
		"APP_ENV": "production", "EXIT_STAGING_DIR": "", "ASSETS_DIR": "/var/lib/merqa/assets", "EXIT_R2_ENDPOINT": "https://exit.r2.example", "EXIT_R2_BUCKET": "exit-archives",
		"EXIT_R2_ACCESS_KEY_ID": "id", "EXIT_R2_SECRET_ACCESS_KEY": "secret"} {
		t.Setenv(k, v)
	}
	cfg, err := NewConfig()
	if err != nil || cfg.ExitStagingDir != "/var/lib/merqa/exit-staging" {
		t.Fatalf("default: %q %v", cfg.ExitStagingDir, err)
	}
	t.Setenv("EXIT_STAGING_DIR", "/srv/exit")
	if cfg, err = NewConfig(); err != nil || cfg.ExitStagingDir != "/srv/exit" {
		t.Fatalf("explicit: %q %v", cfg.ExitStagingDir, err)
	}
	t.Setenv("EXIT_STAGING_DIR", "")
	t.Setenv("ASSETS_DIR", "")
	if _, err = NewConfig(); err == nil || !strings.Contains(err.Error(), "EXIT_STAGING_DIR") {
		t.Fatalf("no directory at all: %v", err)
	}
	for _, k := range []string{"EXIT_R2_ENDPOINT", "EXIT_R2_BUCKET", "EXIT_R2_ACCESS_KEY_ID", "EXIT_R2_SECRET_ACCESS_KEY"} {
		t.Setenv(k, "")
	}
	if cfg, err = NewConfig(); err != nil || cfg.ExitStagingDir != "" {
		t.Fatalf("no exit bucket: %q %v", cfg.ExitStagingDir, err)
	}
	// A staging directory without the bucket changes nothing: Jobs starts and ignores it.
	t.Setenv("EXIT_STAGING_DIR", "/srv/exit")
	if cfg, err = NewConfig(); err != nil || cfg.ExitStagingDir != "" {
		t.Fatalf("staging directory without a bucket: %q %v", cfg.ExitStagingDir, err)
	}
	for assets, want := range map[string]string{"/data/assets/": "/data/exit-staging", "assets": "", "": "", "/": ""} {
		if got := DefaultExitStagingDir(assets); got != want {
			t.Errorf("DefaultExitStagingDir(%q) = %q, want %q", assets, got, want)
		}
	}
}
