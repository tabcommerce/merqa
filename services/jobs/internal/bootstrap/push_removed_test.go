package bootstrap

import (
	"net/http"
	"testing"
	"time"

	"tabcommerce.io/jobs/internal/svc"
)

// The Google and Meta push channels are deleted (docs/plan/2026-11-30-product-feeds-1-push-removal.md):
// leftover deployment variables register neither sync, and Meta Conversions API delivery still runs.
func TestLeftoverPushVariablesRegisterNoJob(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("POSTGRES_DSN", "postgres://localhost/projectw_test")
	t.Setenv("SEALING_KEY", "fixture")
	for name, value := range map[string]string{
		"GOOGLE_OAUTH_CLIENT_ID": "leftover", "GOOGLE_OAUTH_CLIENT_SECRET": "", "JOB_MERCHANT_SYNC_INTERVAL": "not-a-duration",
		"META_APP_ID": "leftover", "META_APP_SECRET": "", "JOB_META_SYNC_INTERVAL": "1s",
	} {
		t.Setenv(name, value)
	}
	cfg, err := svc.NewConfig()
	if err != nil {
		t.Fatalf("leftover push variables refused: %v", err)
	}
	sc := &svc.ServiceContext{Config: cfg, Now: time.Now, HTTP: &http.Client{}}
	_, jobs, _ := NewJobs(sc)
	for _, job := range jobs {
		if job.Name == "merchant_sync" || job.Name == "meta_catalog_sync" {
			t.Errorf("push job %s registered", job.Name)
		}
	}
	conversions, more := newConversions(sc)
	names := []string{}
	for _, job := range more {
		names = append(names, job.Name)
	}
	if conversions.Graph == nil || len(names) != 2 || names[0] != "meta_funnel" || names[1] != "meta_purchase_retention" {
		t.Errorf("Meta Conversions API delivery: %v", names)
	}
}
