package svc

import "testing"

func TestNativeMediaPublicBaseWithoutHostedStaging(t *testing.T) {
	for _, name := range optionalVariables() {
		t.Setenv(name, "")
	}
	t.Setenv("MEDIA_PUBLIC_BASE", "https://files.example.test")
	var cfg Config
	if err := loadOptionalConfig(&cfg); err != nil || cfg.Media.PublicBase != "https://files.example.test" {
		t.Fatalf("native media base %q: %v", cfg.Media.PublicBase, err)
	}
}

func TestRuntimeR2RequiresCompletePublicDestination(t *testing.T) {
	for _, name := range optionalVariables() {
		t.Setenv(name, "")
	}
	var cfg Config
	t.Setenv("MEDIA_R2_PUBLIC_BUCKET", "public")
	if err := loadOptionalConfig(&cfg); err == nil {
		t.Fatal("partial settings accepted")
	}
	t.Setenv("MEDIA_R2_PUBLIC_ENDPOINT", "https://objects.example.test")
	t.Setenv("MEDIA_R2_PUBLIC_ACCESS_KEY_ID", "key")
	t.Setenv("MEDIA_R2_PUBLIC_SECRET_ACCESS_KEY", "secret")
	t.Setenv("MEDIA_PUBLIC_BASE", "https://cdn.example.test")
	if err := loadOptionalConfig(&cfg); err != nil || cfg.Media.PublicObjects.Bucket != "public" {
		t.Fatal(err)
	}
}
