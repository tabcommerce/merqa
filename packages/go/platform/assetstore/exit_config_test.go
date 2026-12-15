package assetstore

import "testing"

func TestExitObjectsRequireDedicatedBucket(t *testing.T) {
	if r, err := ExitObjectsFromEnv(); err != nil || r.Bucket != "" {
		t.Fatalf("unconfigured: %+v %v", r, err)
	}
	for key, value := range map[string]string{"EXIT_R2_ENDPOINT": "https://r2.example.test", "EXIT_R2_BUCKET": "private-exit", "EXIT_R2_ACCESS_KEY_ID": "fixture", "EXIT_R2_SECRET_ACCESS_KEY": ""} {
		t.Setenv(key, value)
	}
	if _, err := ExitObjectsFromEnv(); err == nil {
		t.Fatal("partial credentials accepted")
	}
	t.Setenv("EXIT_R2_SECRET_ACCESS_KEY", "fixture")
	t.Setenv("EXIT_R2_ENDPOINT", "http://r2.example.test")
	if _, err := ExitObjectsFromEnv(); err == nil {
		t.Fatal("plain HTTP endpoint accepted")
	}
	t.Setenv("EXIT_R2_ENDPOINT", "https://r2.example.test")
	for _, name := range []string{"MEDIA_R2_STAGING_BUCKET", "MEDIA_R2_PUBLIC_BUCKET", "R2_BUCKET", "THEME_OBJECT_R2_BUCKET", "REVIEW_R2_BUCKET"} {
		t.Setenv(name, "PRIVATE-EXIT")
		if _, err := ExitObjectsFromEnv(); err == nil {
			t.Fatalf("shared %s accepted", name)
		}
		t.Setenv(name, "other")
	}
	if r, err := ExitObjectsFromEnv(); err != nil || r.Bucket != "private-exit" {
		t.Fatalf("dedicated bucket: %v", err)
	}
}
