package bootstrap

import (
	"log/slog"
	"testing"
	"time"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/jobs/internal/svc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestSupportDeadlines(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	pgtest.Store(t, db)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sc := &svc.ServiceContext{DB: db, Now: time.Now, Logger: slog.New(slog.DiscardHandler), SealingKey: key}
	_, jobs, _ := NewJobs(sc)
	deadlines := func() map[string]time.Time {
		t.Helper()
		rows, err := sqlc.New(db).RuntimeDeadlines(ctx)
		if err != nil {
			t.Fatal(err)
		}
		due := map[string]time.Time{}
		for _, r := range rows {
			due[r.Name] = r.DueAt.Time
		}
		return due
	}
	for _, name := range []string{"support_wake", "support_cleanup", "support_duty"} {
		if _, ok := deadlines()[name]; ok {
			t.Fatalf("idle store has %s scheduled", name)
		}
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.support_conversations(visitor_hash,last_at) VALUES(sha256('guest'),now()-interval '91 days')`); err != nil {
		t.Fatal(err)
	}
	if deadline, ok := deadlines()["support_cleanup"]; !ok || deadline.After(time.Now()) {
		t.Fatal("missing cleanup deadline")
	}
	found := map[string]bool{}
	for _, job := range jobs {
		if job.Name == "support_cleanup" || job.Name == "support_wake" {
			found[job.Name] = true
			job.Run(ctx)
		}
	}
	if len(found) != 2 {
		t.Fatal("support workers missing")
	}
	if _, ok := deadlines()["support_cleanup"]; ok {
		t.Fatal("expired conversation was not removed")
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.support_conversations(visitor_hash,last_at,needs_reply) VALUES(sha256('new'),now()-interval '20 minutes',true)`); err != nil {
		t.Fatal(err)
	}
	if deadline, ok := deadlines()["support_duty"]; !ok || deadline.After(time.Now()) {
		t.Fatal("missing overdue queue deadline")
	}
	for _, job := range jobs {
		if job.Name == "support_duty" {
			job.Run(ctx)
		}
	}
	if _, ok := deadlines()["support_duty"]; ok {
		t.Fatal("unnecessary duty sweep after alert")
	}
}
