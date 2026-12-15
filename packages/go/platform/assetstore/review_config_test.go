package assetstore

import "testing"

func TestReviewObjectsRequireDedicatedBucket(t *testing.T) {
	for key, value := range map[string]string{"REVIEW_R2_ENDPOINT": "https://r2.example.test", "REVIEW_R2_BUCKET": "private-ugc", "REVIEW_R2_ACCESS_KEY_ID": "fixture", "REVIEW_R2_SECRET_ACCESS_KEY": ""} {
		t.Setenv(key, value)
	}
	if _, err := ReviewObjectsFromEnv(); err == nil {
		t.Fatal("partial credentials accepted")
	}
	t.Setenv("REVIEW_R2_SECRET_ACCESS_KEY", "fixture")
	for _, name := range []string{"MEDIA_R2_STAGING_BUCKET", "MEDIA_R2_PUBLIC_BUCKET", "R2_BUCKET", "THEME_OBJECT_R2_BUCKET"} {
		t.Setenv(name, "PRIVATE-UGC")
		if _, err := ReviewObjectsFromEnv(); err == nil {
			t.Fatalf("shared %s accepted", name)
		}
		t.Setenv(name, "other")
	}
	if r, err := ReviewObjectsFromEnv(); err != nil || r.Bucket != "private-ugc" {
		t.Fatalf("dedicated bucket: %v", err)
	}
}
