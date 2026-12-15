package enginemetrics

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSnapshot(t *testing.T) {
	s := new(Snapshot)
	now := time.Unix(2000, 0)
	if got := s.Text(now); strings.Contains(got, "payment") || strings.Contains(got, "queue") || strings.Contains(got, "success") {
		t.Fatal(got)
	}
	s.Queue(time.Time{}, now)
	s.Payment(Payment{Updated: 2000})
	got := s.Text(now)
	if strings.Contains(got, "oldest") || !strings.Contains(got, "merqa_payment_pending 0\n") || !strings.Contains(got, "merqa_queue_updated_timestamp_seconds 2000\n") {
		t.Fatal(got)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			s.Queue(now.Add(-time.Minute), now)
			s.Payment(Payment{Updated: 2000, Pending: 2, Oldest: 1900, Findings: 7})
			s.Text(now)
		})
	}
	wg.Wait()
	got = s.Text(now.Add(30 * time.Minute))
	for _, want := range []string{"merqa_queue_oldest_age_seconds 1860", "merqa_payment_pending 2", "merqa_payment_pending_oldest_age_seconds 1900", "merqa_payment_reconciliation_findings 7", "merqa_payment_updated_timestamp_seconds 2000"} {
		if !strings.Contains(got, want+"\n") {
			t.Fatal(got)
		}
	}
}

func TestMediaSample(t *testing.T) {
	s := new(Snapshot)
	now := time.Unix(2000, 0)
	if got := s.Text(now); strings.Contains(got, "merqa_media_") {
		t.Fatal(got)
	}
	s.Media(1<<35, now)
	if got := s.Text(now.Add(time.Hour)); got != "merqa_media_updated_timestamp_seconds 2000\nmerqa_media_bytes 34359738368\n" {
		t.Fatal(got)
	}
	s.Media(0, now.Add(time.Second))
	if got := s.Text(now.Add(time.Hour)); got != "merqa_media_updated_timestamp_seconds 2001\nmerqa_media_bytes 0\n" {
		t.Fatal(got)
	}
}

func TestBuildOnlyAfterSchemaCheck(t *testing.T) {
	s := new(Snapshot)
	s.Start("18.2 (package metadata)", "")
	if strings.Contains(s.Text(time.Now()), "schema=") {
		t.Fatal("reported schema before startup validation")
	}
	s.Lease(false)
	got := s.Text(time.Now())
	if !strings.Contains(got, `postgres="18.2",schema="`) || strings.Contains(got, "package metadata") || !strings.Contains(got, "merqa_lease_held 0\n") {
		t.Fatal(got)
	}
}

func TestImageVersionDoesNotExposeRegistryOrStore(t *testing.T) {
	for ref, want := range map[string]string{
		"registry:5000/customer/store:2026-12-10":    "2026-12-10",
		"registry/customer:v1.2.3":                   "v1.2.3",
		"customer@sha256:" + strings.Repeat("a", 64): "sha256:" + strings.Repeat("a", 64),
		"registry/customer:order-123":                "dev",
		"merqa:local":                                "dev",
	} {
		if got := imageVersion(ref); got != want {
			t.Errorf("%q: got %q", ref, got)
		}
	}
}
