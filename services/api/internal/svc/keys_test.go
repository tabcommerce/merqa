package svc

import (
	"testing"

	"tabcommerce.io/platform/sealedbox"
)

// PLT-15, APP-15: the sealing key can rotate (previous keys still open boxes) without changing
// the keys derived from it, because derived keys follow KEY_DERIVATION_ROOT when it is set.
func TestSealingRotationSettings(t *testing.T) {
	configEnv(t)
	t.Setenv("APP_ENV", "development")
	t.Setenv("SEALING_KEY_PREVIOUS", "old-a,old-b")
	t.Setenv("KEY_DERIVATION_ROOT", "pinned-root")
	t.Setenv("SEALING_WRITE_VERSIONED", "true")
	cfg, err := NewConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SealingKeyPrevious != "old-a,old-b" || cfg.KeyDerivationRoot != "pinned-root" || !cfg.SealingWriteVersioned {
		t.Fatalf("config = %+v", cfg)
	}
	t.Setenv("SEALING_WRITE_VERSIONED", "sometimes")
	if _, err := NewConfig(); err == nil {
		t.Fatal("an invalid SEALING_WRITE_VERSIONED was accepted")
	}

	current, _ := sealedbox.GenerateKey()
	sc := &ServiceContext{SealingKey: current, Config: Config{KeyDerivationRoot: "pinned-root"}}
	if sc.KeyRoot() != "pinned-root" {
		t.Fatalf("root = %q, want KEY_DERIVATION_ROOT", sc.KeyRoot())
	}
	sc.Config.KeyDerivationRoot = ""
	if sc.KeyRoot() != current.Encode() {
		t.Fatal("without KEY_DERIVATION_ROOT derived keys follow the sealing key")
	}
	if (&ServiceContext{}).KeyRoot() != "" {
		t.Fatal("no keys, no root")
	}
}
