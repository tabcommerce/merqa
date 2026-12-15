// Package conflict runs the real Jobs collector against the isolated schema
// and private object directory held by the API's staged-conflict test.
package conflict

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/jobs/internal/modules/themegc"
	"tabcommerce.io/platform/assetstore"
)

func TestCollectStagedConflict(t *testing.T) {
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(os.Getenv("THEME_CONFLICT_DSN"))
	if err != nil || !regexp.MustCompile(`^pgtest_c_[0-9]+_[0-9]+$`).MatchString(cfg.ConnConfig.Database) {
		t.Fatal("expected a disposable clone")
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := os.Getenv("THEME_CONFLICT_OBJECTS")
	if root == "" {
		t.Fatal("missing fixture objects")
	}
	objects := assetstore.NewDirectoryThemeObjects(root)
	service := themegc.Service{DB: db, ContentObjects: objects}
	defer service.Close()
	run := func() {
		t.Helper()
		if err := service.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	run()
	var candidates int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM theme_content_objects WHERE candidate_at IS NOT NULL`).Scan(&candidates); err != nil || candidates != 0 {
		t.Fatalf("live leases: %d candidates, %v", candidates, err)
	}
	if _, err := db.Exec(ctx, `UPDATE theme_content_objects SET protected_until=now()-interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	run()
	result, err := db.Exec(ctx, `UPDATE theme_content_objects SET candidate_at=now()-interval '49 hours' WHERE candidate_at IS NOT NULL`)
	if err != nil || result.RowsAffected() != 1 {
		t.Fatalf("expected one orphan in grace: %d, %v", result.RowsAffected(), err)
	}
	// Make a second claim necessary; missing provider keys are already
	// deleted and Jobs finalizes those rows idempotently.
	if _, err := db.Exec(ctx, `INSERT INTO theme_content_objects(kind,sha256,size,verified,protected_until,candidate_at)
		SELECT 'objects',sha256(int4send(i)),4,true,now()-interval '50 hours',now()-interval '49 hours' FROM generate_series(1,20) i`); err != nil {
		t.Fatal(err)
	}
	saveURL, err := url.Parse(os.Getenv("THEME_CONFLICT_SAVE"))
	if err != nil || saveURL.Scheme != "http" || saveURL.Hostname() != "127.0.0.1" {
		t.Fatal("expected loopback save fixture")
	}
	deletions := 0
	service.ContentObjects = deleteFunc(func(ctx context.Context, ref assetstore.ThemeObjectRef) error {
		deletions++
		if deletions == 21 {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, saveURL.String(), nil)
			if err != nil {
				return err
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return err
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusNoContent {
				return fmt.Errorf("concurrent save status %d", resp.StatusCode)
			}
		}
		return objects.Delete(ctx, ref)
	})
	run()
	if deletions != 21 {
		t.Fatalf("collected %d generations", deletions)
	}
}

type deleteFunc func(context.Context, assetstore.ThemeObjectRef) error

func (f deleteFunc) Delete(ctx context.Context, ref assetstore.ThemeObjectRef) error {
	return f(ctx, ref)
}
