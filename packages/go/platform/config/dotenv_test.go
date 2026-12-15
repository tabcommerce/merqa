package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDotEnvKeepsRealEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	content := "PW_DOTENV_A=from-file\nPW_DOTENV_B=\"quoted value\"\n# comment\nexport PW_DOTENV_C=c # trailing\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PW_DOTENV_A", "from-process")
	t.Setenv("PW_DOTENV_B", "")
	t.Setenv("PW_DOTENV_C", "")

	if err := LoadDotEnv(path); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"PW_DOTENV_A": "from-process",
		"PW_DOTENV_B": "quoted value",
		"PW_DOTENV_C": "c",
	}
	for key, value := range want {
		if got := os.Getenv(key); got != value {
			t.Errorf("%s = %q, want %q", key, got, value)
		}
	}
}

func TestLoadDotEnvIgnoresMissingFile(t *testing.T) {
	if err := LoadDotEnv(filepath.Join(t.TempDir(), "missing.env")); err != nil {
		t.Fatalf("missing file should be ignored, got %v", err)
	}
}
