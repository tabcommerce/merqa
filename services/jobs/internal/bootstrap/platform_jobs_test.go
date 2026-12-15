package bootstrap

import (
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/jobs/internal/svc"
	"tabcommerce.io/platform/sealedbox"
)

func TestMediaJobRequiresSeparateConfiguredPoolsAndValidator(t *testing.T) {
	validator, err := exec.LookPath("true")
	if err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"MEDIA_R2_STAGING_", "MEDIA_R2_PUBLIC_"} {
		for _, field := range []string{"ENDPOINT", "BUCKET", "ACCESS_KEY_ID", "SECRET_ACCESS_KEY"} {
			t.Setenv(prefix+field, "")
		}
	}
	t.Setenv("MEDIA_PDF_VALIDATOR", "")
	t.Setenv("MEDIA_RASTER_TOOL", "")
	sc := &svc.ServiceContext{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), HTTP: &http.Client{}}
	countJobs := func() int {
		_, jobs, _ := NewJobs(sc)
		count := 0
		for _, job := range jobs {
			if job.Name == "merchant_media_publish" {
				count++
			}
		}
		return count
	}
	if countJobs() != 0 {
		t.Fatal("media worker enabled without configuration")
	}
	t.Setenv("MEDIA_R2_STAGING_BUCKET", "staging-bucket")
	if err := validateMedia(); err == nil || !strings.Contains(err.Error(), "media publication") {
		t.Fatalf("partial pool accepted: %v", err)
	}
	for _, prefix := range []string{"MEDIA_R2_STAGING_", "MEDIA_R2_PUBLIC_"} {
		t.Setenv(prefix+"ENDPOINT", "https://example.r2.cloudflarestorage.com")
		t.Setenv(prefix+"BUCKET", "staging-bucket")
		t.Setenv(prefix+"ACCESS_KEY_ID", "example")
		t.Setenv(prefix+"SECRET_ACCESS_KEY", "test")
	}
	t.Setenv("MEDIA_PDF_VALIDATOR", validator)
	t.Setenv("MEDIA_RASTER_TOOL", validator)
	if err := validateMedia(); err == nil || !strings.Contains(err.Error(), "separate") {
		t.Fatalf("shared bucket accepted: %v", err)
	}
	t.Setenv("MEDIA_R2_PUBLIC_BUCKET", "public-bucket")
	if err := validateMedia(); err == nil || !strings.Contains(err.Error(), "qpdf 12+") {
		t.Fatalf("unsupported executable used as the PDF validator: %v", err)
	}
	qpdf := filepath.Join(t.TempDir(), "qpdf")
	qpdfScript := `#!/bin/sh
case "$1" in
  --version) printf 'qpdf version 12.4.2\n' ;;
  --help=all) printf '%s\n' '--parser-max-nesting --max-stream-filters' ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(qpdf, []byte(qpdfScript), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDIA_PDF_VALIDATOR", qpdf)
	if err := validateMedia(); err == nil || !strings.Contains(err.Error(), "ImageMagick 7.1+") {
		t.Fatalf("unsupported executable used as the raster processor: %v", err)
	}
	magick := filepath.Join(t.TempDir(), "magick")
	script := `#!/bin/sh
case "$1 $2" in
  '-version ') printf 'Version: ImageMagick 7.1.2-36 test\n' ;;
  '-list policy') printf 'Path: %s/policy.xml\n' "$MAGICK_CONFIGURE_PATH" ;;
  '-list format') printf 'JPEG JPEG rw-\nPNG PNG rw-\nWEBP WEBP rw+\nGIF GIF rw+\nAVIF HEIC rw+\n' ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(magick, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDIA_RASTER_TOOL", magick)
	t.Setenv("MEDIA_PUBLIC_BASE", "https://media.example.test")
	t.Setenv("MEDIA_API_ORIGIN", "")
	if err := validateMedia(); err == nil {
		t.Fatal("hosted media started without the API origin its controls carry")
	}
	t.Setenv("MEDIA_API_ORIGIN", "https://api.example.test")
	if err := validateMedia(); err != nil || countJobs() != 1 {
		t.Fatalf("configured publisher not scheduled: %v", err)
	}
}

// One build runs every feature's task: no second edition adds or removes any.
func TestPlatformJobsAreScheduledOnce(t *testing.T) {
	key, _ := sealedbox.GenerateKey()
	sc := &svc.ServiceContext{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), HTTP: &http.Client{}, SealingKey: key}
	_, jobs, _ := NewJobs(sc)
	counts := map[string]int{}
	for _, job := range jobs {
		counts[job.Name]++
	}
	for _, name := range []string{"market_fx", "application_events"} {
		if counts[name] != 1 {
			t.Fatalf("expected exactly one %s job, got %v", name, counts)
		}
	}
	// Retired with the multi-tenant service: billing, the Edge host sync and the Bridge release channel.
	for _, name := range []string{"form_mailbox", "form_intake_retention", "app_data_retention", "app_reconcile", "app_events", "billing_reconcile", "edge_sync", "edge_purge", "checkout_health", "backlog_age", "signup_retention", "payment_reconcile", "bridge_rollouts"} {
		if counts[name] != 0 {
			t.Fatalf("the retired %s job is still scheduled: %v", name, counts)
		}
	}
}

// Jobs subscribes to the events required by custom webhooks.
func TestWebhookConsumerRegistered(t *testing.T) {
	key, _ := sealedbox.GenerateKey()
	sc := &svc.ServiceContext{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), HTTP: &http.Client{}, SealingKey: key}
	delivery := appDelivery(sc)
	if delivery == nil {
		t.Fatalf("missing webhook consumer: %+v", delivery)
	}
	if names := strings.Join(platformevents.Names(), ","); !strings.Contains(names, "apps") || strings.Contains(names, "billing") {
		t.Fatalf("registered consumers: %s", names)
	}
}
