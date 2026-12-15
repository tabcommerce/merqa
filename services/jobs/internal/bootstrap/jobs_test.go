package bootstrap

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"tabcommerce.io/jobs/internal/modules/feeds"
	"tabcommerce.io/jobs/internal/svc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestReviewInvitationsScheduled(t *testing.T) {
	sc := &svc.ServiceContext{Now: time.Now, HTTP: &http.Client{}}
	_, jobs, _ := NewJobs(sc)
	for _, job := range jobs {
		if job.Name == "review_invitations" {
			return
		}
	}
	t.Fatal("review invitation sweep missing")
}

func TestFeedSweepSkipsEnrolledStoresWithoutPlatformCatalogProducer(t *testing.T) {
	ctx, db := t.Context(), pgtest.FreshDB(t)
	pgtest.Store(t, db)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	var pilotCalls, legacyCalls atomic.Int32
	server := func(calls *atomic.Int32) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(s.Close)
		return s
	}
	upstream := server(&legacyCalls)
	sc := &svc.ServiceContext{DB: db, SealingKey: key, Logger: slog.New(slog.DiscardHandler), Now: time.Now, HTTP: upstream.Client(), ThemeObjects: assetstore.NewDirectoryThemeObjects(t.TempDir()),
		Config: svc.Config{}}
	_, jobs, _ := NewJobs(sc)
	for _, job := range jobs {
		if job.Name == feeds.Job {
			job.Run(ctx)
			if pilotCalls.Load() != 0 || legacyCalls.Load() != 0 {
				t.Fatalf("legacy Bridge calls by store: enrolled=%d unselected=%d", pilotCalls.Load(), legacyCalls.Load())
			}
			return
		}
	}
	t.Fatal("product Feed sweep not registered")
}

func TestProductFeedSweepTimeout(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("POSTGRES_DSN", "postgres://localhost/projectw_test")
	t.Setenv("SEALING_KEY", "fixture")
	cfg, err := svc.NewConfig()
	if err != nil {
		t.Fatal(err)
	}
	sc := &svc.ServiceContext{Config: cfg, Now: time.Now, HTTP: &http.Client{}}
	_, jobs, _ := NewJobs(sc)
	for _, job := range jobs {
		if job.Name == feeds.Job {
			if job.Timeout != feeds.SweepTimeout {
				t.Fatalf("product_feeds timeout = %s, want %s", job.Timeout, feeds.SweepTimeout)
			}
			if feeds.SweepTimeout <= feeds.StoreTimeout || feeds.SweepTimeout > 15*time.Minute {
				t.Fatalf("SweepTimeout = %s, StoreTimeout = %s", feeds.SweepTimeout, feeds.StoreTimeout)
			}
			return
		}
	}
	t.Fatalf("job %q not registered", feeds.Job)
}
