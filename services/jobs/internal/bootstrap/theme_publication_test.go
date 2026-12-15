package bootstrap

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"io"
	"log/slog"
	"net/http"
	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/jobs/internal/svc"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestScheduledPublicationRegisteredJob(t *testing.T) {
	ctx := context.Background()
	db := pgtest.FreshDB(t)
	pgtest.Store(t, db)
	theme, rev, op := uuid.New(), uuid.New(), uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, e := db.Exec(ctx, sql, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec(`INSERT INTO themes(id,name,role) VALUES ($1, 'Scheduled worker', 'unpublished')`, theme)
	exec(`INSERT INTO theme_revisions(id,theme_id,theme_version,source,digest) VALUES ($1, $2, 1, 'install', sha256('worker'::bytea))`, rev, theme)
	raw, _ := json.Marshal(themedev.PublicationRequest{OperationID: op, RevisionID: rev})
	exec(`INSERT INTO theme_schedules(id,theme_id,revision_id,theme_version,request,request_hash,requires_custom_data,run_at) VALUES ($1, $2, $3, 1, $4, sha256('worker'::bytea), true, now()-interval '1 minute')`, op, theme, rev, raw)
	sc := &svc.ServiceContext{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: time.Now, HTTP: http.DefaultClient}
	_, jobs, _ := NewJobs(sc)
	found := false
	for _, job := range jobs {
		if job.Close != nil {
			defer job.Close()
		}
		if job.Name != "theme_publication" {
			continue
		}
		found = true

		job.Run(ctx)
	}
	if !found {
		t.Fatal("scheduled publication job is not registered")
	}
	var state string
	if e := db.QueryRow(ctx, `SELECT state FROM theme_schedules WHERE id=$1`, op).Scan(&state); e != nil || state != "committed" {
		t.Fatalf("registered worker outcome %s %v", state, e)
	}
}
