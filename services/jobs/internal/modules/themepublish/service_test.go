package themepublish

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"sync"
	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

type fixture struct {
	db                                      *pgxpool.Pool
	store, live, draft, revision, operation uuid.UUID
	now                                     time.Time
}

func scheduled(t *testing.T) fixture {
	t.Helper()
	db := pgtest.IsolatedPool(t)
	f := fixture{db: db, store: pgtest.Store(t, db), live: uuid.New(), draft: uuid.New(), revision: uuid.New(), operation: uuid.New(), now: time.Now().UTC()}
	lr := uuid.New()
	exec(t, db, `INSERT INTO themes(id,name,role) VALUES ($1, 'old', 'main'), ($2, 'new', 'unpublished')`, f.live, f.draft)
	exec(t, db, `INSERT INTO theme_revisions(id,theme_id,theme_version,source,digest) VALUES ($1, $2, 1, 'install', sha256('old'::bytea)), ($3, $4, 1, 'copy', sha256('new'::bytea))`, lr, f.live, f.revision, f.draft)
	exec(t, db, `INSERT INTO theme_publication_pins(slot,revision_id) VALUES ('current', $1)`, lr)
	req := themedev.PublicationRequest{OperationID: f.operation, RevisionID: f.revision, ExpectedMainThemeID: &f.live, ExpectedMainRevisionID: &lr}
	raw, _ := json.Marshal(req)
	exec(t, db, `INSERT INTO theme_schedules(id,theme_id,revision_id,theme_version,request,request_hash,requires_custom_data,run_at) VALUES ($1, $2, $3, 1, $4, sha256('intent'::bytea), false, $5)`, f.operation, f.draft, f.revision, raw, f.now.Add(-time.Minute))
	return f
}
func exec(t *testing.T, db *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, e := db.Exec(context.Background(), sql, args...); e != nil {
		t.Fatal(e)
	}
}
func state(t *testing.T, f fixture) string {
	t.Helper()
	var s string
	if e := f.db.QueryRow(context.Background(), `SELECT state FROM theme_schedules WHERE id=$1`, f.operation).Scan(&s); e != nil {
		t.Fatal(e)
	}
	return s
}
func TestScheduledPublicationAtomicReplayAndDrift(t *testing.T) {
	t.Run("commit and concurrent replay", func(t *testing.T) {
		f := scheduled(t)
		s := Service{DB: f.db, Now: func() time.Time { return f.now }}
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		for range 2 {
			wg.Add(1)
			go func() { defer wg.Done(); errs <- s.RunOne(context.Background(), f.store, f.operation) }()
		}
		wg.Wait()
		close(errs)
		for e := range errs {
			if e != nil {
				t.Fatal(e)
			}
		}
		if state(t, f) != "committed" {
			t.Fatal("due publication did not commit")
		}
		var main uuid.UUID
		var receipts, pins int
		if e := f.db.QueryRow(context.Background(), `SELECT id FROM themes WHERE role='main'`).Scan(&main); e != nil || main != f.draft {
			t.Fatalf("main %v %v", main, e)
		}
		if e := f.db.QueryRow(context.Background(), `SELECT count(*) FROM theme_publications WHERE id=$1`, f.operation).Scan(&receipts); e != nil || receipts != 1 {
			t.Fatalf("receipt %d %v", receipts, e)
		}
		if e := f.db.QueryRow(context.Background(), `SELECT count(*) FROM theme_publication_pins`).Scan(&pins); e != nil || pins != 2 {
			t.Fatalf("pins %d %v", pins, e)
		}
	})
	t.Run("manual edit wins", func(t *testing.T) {
		f := scheduled(t)
		exec(t, f.db, `UPDATE themes SET version=2 WHERE id=$1`, f.live)
		s := Service{DB: f.db, Now: func() time.Time { return f.now }}
		if e := s.RunOne(context.Background(), f.store, f.operation); e != nil {
			t.Fatal(e)
		}
		if state(t, f) != "failed" {
			t.Fatal("stale schedule remained active")
		}
	})
}
func TestScheduledPublicationRecoveryAndExit(t *testing.T) {
	t.Run("capability retry bounded", func(t *testing.T) {
		f := scheduled(t)
		exec(t, f.db, `UPDATE theme_schedules SET requires_custom_data=true`)
		s := Service{DB: f.db, Now: func() time.Time { return f.now }, Capability: func(context.Context, uuid.UUID) error { return errors.New("unavailable") }}
		if e := s.RunOne(context.Background(), f.store, f.operation); e != nil {
			t.Fatal(e)
		}
		if state(t, f) != "pending" {
			t.Fatal("transient read failed permanently")
		}
		f.now = f.now.Add(25 * time.Hour)
		if e := s.RunOne(context.Background(), f.store, f.operation); e != nil {
			t.Fatal(e)
		}
		if state(t, f) != "failed" {
			t.Fatal("overdue schedule not resolved")
		}
	})
	t.Run("cancel during capability read", func(t *testing.T) {
		f := scheduled(t)
		exec(t, f.db, `UPDATE theme_schedules SET requires_custom_data=true`)
		s := Service{DB: f.db, Now: func() time.Time { return f.now }, Capability: func(context.Context, uuid.UUID) error {
			exec(t, f.db, `UPDATE theme_schedules SET state='cancelled'`)
			return nil
		}}
		if e := s.RunOne(context.Background(), f.store, f.operation); e != nil {
			t.Fatal(e)
		}
		if state(t, f) != "cancelled" {
			t.Fatal("cancel overwritten")
		}
	})
	t.Run("exited store", func(t *testing.T) {
		f := scheduled(t)
		exec(t, f.db, `INSERT INTO store_exit DEFAULT VALUES`)
		s := Service{DB: f.db, Now: func() time.Time { return f.now }}
		if e := s.RunOne(context.Background(), f.store, f.operation); e != nil {
			t.Fatal(e)
		}
		if state(t, f) != "cancelled" {
			t.Fatal("store exit did not cancel")
		}
	})
	t.Run("future untouched", func(t *testing.T) {
		f := scheduled(t)
		s := Service{DB: f.db, Now: func() time.Time { return f.now.Add(-time.Hour) }}
		if e := s.RunOne(context.Background(), f.store, f.operation); e != nil {
			t.Fatal(e)
		}
		if state(t, f) != "pending" {
			t.Fatal("early publish")
		}
	})
}

func TestScheduledPublicationRollbackAndRecovery(t *testing.T) {
	f := scheduled(t)
	s := Service{DB: f.db, Now: func() time.Time { return f.now }}
	exec(t, f.db, `CREATE FUNCTION refuse_schedule_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.state='committed' THEN RAISE EXCEPTION 'injected commit failure'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_commit BEFORE UPDATE ON theme_schedules FOR EACH ROW EXECUTE FUNCTION refuse_schedule_commit()`)
	if e := s.RunOne(context.Background(), f.store, f.operation); e == nil {
		t.Fatal("injected persistence failure ignored")
	}
	var main uuid.UUID
	var count int
	if e := f.db.QueryRow(context.Background(), `SELECT id FROM themes WHERE role='main'`).Scan(&main); e != nil || main != f.live {
		t.Fatalf("partial main swap %v %v", main, e)
	}
	if e := f.db.QueryRow(context.Background(), `SELECT count(*) FROM theme_publications`).Scan(&count); e != nil || count != 0 {
		t.Fatalf("partial receipt %d %v", count, e)
	}
	if state(t, f) != "pending" {
		t.Fatal("rollback lost pending intent")
	}
	exec(t, f.db, `DROP TRIGGER reject_commit ON theme_schedules; DROP FUNCTION refuse_schedule_commit()`)
	exec(t, f.db, `UPDATE theme_schedules SET requires_custom_data=true`)
	s.Capability = func(context.Context, uuid.UUID) error { return errors.New("temporary read error") }
	if e := s.RunOne(context.Background(), f.store, f.operation); e != nil {
		t.Fatal(e)
	}
	if state(t, f) != "pending" {
		t.Fatal("temporary capability outcome not retained")
	}
	s.Capability = func(context.Context, uuid.UUID) error { return nil }
	if e := s.RunOne(context.Background(), f.store, f.operation); e != nil {
		t.Fatal(e)
	}
	if state(t, f) != "committed" {
		t.Fatal("retry did not converge")
	}
}

func TestScheduledPublicationSourceDrift(t *testing.T) {
	f := scheduled(t)
	var source uuid.UUID
	if e := f.db.QueryRow(context.Background(), `SELECT id FROM theme_revisions WHERE theme_id=$1`, f.live).Scan(&source); e != nil {
		t.Fatal(e)
	}
	exec(t, f.db, `INSERT INTO theme_origins(theme_id,source_theme_id,source_revision_id) VALUES ($1, $2, $3)`, f.draft, f.live, source)
	exec(t, f.db, `UPDATE theme_schedules SET request=jsonb_set(request,'{expected_source_revision_id}',to_jsonb($1::text))`, source.String())
	exec(t, f.db, `INSERT INTO theme_revisions(theme_id,theme_version,source,digest) VALUES ($1, 2, 'save', sha256('source change'::bytea))`, f.live)
	s := Service{DB: f.db, Now: func() time.Time { return f.now }}
	if e := s.RunOne(context.Background(), f.store, f.operation); e != nil {
		t.Fatal(e)
	}
	if state(t, f) != "failed" {
		t.Fatal("unreviewed source revision published")
	}
}
