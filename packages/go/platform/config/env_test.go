package config

import (
	"strings"
	"testing"
)

func TestListenAddress(t *testing.T) {
	cases := map[string]string{
		"8080":           ":8080",
		":8080":          ":8080",
		"127.0.0.1:8080": "127.0.0.1:8080",
	}
	for input, want := range cases {
		if got := ListenAddress(input); got != want {
			t.Errorf("ListenAddress(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestRequiredRejectsBlank(t *testing.T) {
	t.Setenv("PW_TEST_REQUIRED", "  ")
	if _, err := Required("PW_TEST_REQUIRED"); err == nil {
		t.Fatal("expected blank value to be rejected")
	}
}

func TestIntRejectsGarbage(t *testing.T) {
	t.Setenv("PW_TEST_INT", "abc")
	if _, err := Int("PW_TEST_INT", 1); err == nil {
		t.Fatal("expected non-integer value to be rejected")
	}
}

func TestEnvironmentAcceptsOnlyKnownNames(t *testing.T) {
	for env, valid := range map[string]bool{"development": true, "test": true, "production": true, " production ": true, "": false, "staging": false, "prod": false, "Production": false} {
		t.Setenv("APP_ENV", env)
		if got, err := Environment(); (err == nil) != valid || (valid && got != strings.TrimSpace(env)) {
			t.Errorf("APP_ENV=%q: %q, %v", env, got, err)
		}
	}
}
