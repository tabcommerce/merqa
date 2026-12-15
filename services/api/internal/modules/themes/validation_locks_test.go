package themes

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/rendertest"
)

// lockProbe watches theme validations (architecture review A5: validation
// never runs inside a theme write transaction). Validation goes through an
// executor, as in production; this one runs the real subprocess and,
// as each validation starts, records whatever the service holds: an open
// transaction on any of its connections, the body advisory lock, or the
// store row. during runs next, so a test can race a validation.
type lockProbe struct {
	t      *testing.T
	app    string // application_name of the service's connections
	others *pgxpool.Pool
	store  uuid.UUID

	mu     sync.Mutex
	calls  int
	held   []string
	during func(call int)
	after  func(ctx context.Context, call int)
}

// probedService is a theme service on a pool of its own, tagged so the probe
// can find its sessions; primary stores documents as content objects.
func probedService(t *testing.T, primary bool) (*Service, *pgxpool.Pool, *lockProbe) {
	t.Helper()
	others := pgtest.Pool(t)
	cfg, err := pgxpool.ParseConfig(others.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	app := "themes-probe-" + uuid.NewString()[:8]
	cfg.ConnConfig.RuntimeParams["application_name"] = app
	cfg.ConnConfig.RuntimeParams["synchronous_commit"] = "off"
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := New(Deps{DB: pool, Assets: assetstore.Dir{Root: filepath.Join(t.TempDir(), "assets")}})
	if primary {
		s.deps.ContentObjects = assetstore.NewDirectoryThemeObjects(t.TempDir())
	}
	return s, pool, &lockProbe{t: t, app: app, others: others}
}

// ctx is a request context whose validations the probe watches.
func (p *lockProbe) ctx(store uuid.UUID) context.Context {
	p.store = store
	pool := rendertest.New(p.t)
	return client.WithExecutor(context.Background(), func(ctx context.Context, _ string, build func() ([]byte, error)) ([]byte, error) {
		p.mu.Lock()
		p.calls++
		call := p.calls
		p.mu.Unlock()
		p.check(ctx)
		if p.during != nil {
			p.during(call)
		}
		out, err := pool.Run(ctx, store.String(), build)
		if p.after != nil {
			p.after(ctx, call)
		}
		return out, err
	})
}

func (p *lockProbe) check(ctx context.Context) {
	var open int
	var advisory bool
	err := p.others.QueryRow(ctx, `SELECT count(*) FILTER (WHERE a.xact_start IS NOT NULL),
		 EXISTS(SELECT 1 FROM pg_locks l JOIN pg_stat_activity x ON x.pid=l.pid
		  WHERE x.application_name=$1 AND l.locktype='advisory' AND l.objid=1464819720 AND l.granted)
		FROM pg_stat_activity a WHERE a.application_name=$1`, p.app).Scan(&open, &advisory)
	if err != nil {
		p.t.Error(err)
		return
	}
	var held []string
	if open > 0 {
		held = append(held, fmt.Sprintf("%d open transaction(s)", open))
	}
	if advisory {
		held = append(held, "the body advisory lock")
	}
	// Row locks are not listed in pg_locks: try the store row from another session.
	tx, err := p.others.Begin(ctx)
	if err != nil {
		p.t.Error(err)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // probe only
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout='200ms'`); err != nil {
		p.t.Error(err)
		return
	}
	if _, err := tx.Exec(ctx, `SELECT singleton FROM stores WHERE singleton FOR NO KEY UPDATE`); err != nil {
		held = append(held, "the store row")
	}
	if len(held) > 0 {
		p.mu.Lock()
		p.held = append(p.held, strings.Join(held, " and "))
		p.mu.Unlock()
	}
}

// verify fails the test unless at least one validation ran and none held anything.
func (p *lockProbe) verify(t *testing.T, what string) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.calls == 0 {
		t.Fatalf("%s ran no validation", what)
	}
	if len(p.held) > 0 {
		t.Fatalf("%s validated while holding %v", what, p.held)
	}
}

func themeVersion(t *testing.T, pool *pgxpool.Pool, store, id uuid.UUID) (version int64, revisions int) {
	t.Helper()
	err := pool.QueryRow(context.Background(), `SELECT t.version,(SELECT count(*) FROM theme_revisions r WHERE r.theme_id=t.id)
		FROM themes t WHERE t.id=$1`, id).Scan(&version, &revisions)
	if err != nil {
		t.Fatal(err)
	}
	return version, revisions
}

func storageModes(t *testing.T, run func(t *testing.T, primary bool)) {
	for _, primary := range []bool{false, true} {
		name := "theme_blobs"
		if primary {
			name = "content_objects"
		}
		t.Run(name, func(t *testing.T) { run(t, primary) })
	}
}

func TestSaveValidatesWithoutLocks(t *testing.T) {
	storageModes(t, func(t *testing.T, primary bool) {
		s, pool, probe := probedService(t, primary)
		store := pgtest.Store(t, pool)
		th, err := s.InstallStarter(context.Background(), store, "")
		if err != nil {
			t.Fatal(err)
		}
		index := doc(t, s, store, th.ID, "templates/index.json")
		ctx := probe.ctx(store)
		content := strings.Replace(merchantIndex, "Ours", uuid.NewString(), 1)
		if primary {
			probe.during = func(int) {
				var present bool
				err := probe.others.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM theme_content_objects WHERE sha256=$1)`, sumOf([]byte(content))).Scan(&present)
				if err != nil || present {
					t.Errorf("new body already staged during validation: %v", err)
				}
			}
		}
		if _, _, err := s.Save(ctx, store, th.ID, []Change{{Path: index.Path, Content: []byte(content), ExpectedSHA256: index.SHA256}}); err != nil {
			t.Fatal(err)
		}
		probe.verify(t, "Save")
		if body(t, s, store, th.ID, index.Path) != content {
			t.Fatal("save not written")
		}
		var referenced bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM theme_body_references WHERE sha256=$1)`, sumOf([]byte(content))).Scan(&referenced); err != nil || !referenced {
			t.Fatalf("saved body not referenced: %v", err)
		}
	})
}

func TestSaveContentValidatesWithoutLocks(t *testing.T) {
	s, pool, probe := probedService(t, false)
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(context.Background(), store, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := probe.ctx(store)
	content, err := s.Content(ctx, store, th.ID, "fr_FR")
	if err != nil || len(content.Fields) == 0 {
		t.Fatalf("content %d %v", len(content.Fields), err)
	}
	value := "Bonjour"
	if _, err := s.SaveContent(ctx, store, th.ID, "fr_FR", content.Version, []ContentValue{reviewValue(content.Fields[0], &value)}); err != nil {
		t.Fatal(err)
	}
	probe.verify(t, "SaveContent")
}

// A save whose validation another save of the same file overtakes: exactly
// one wins, the stale one gets the per-file conflict, the winner is stored.
func TestSaveRacedOnSameFileKeepsWinner(t *testing.T) {
	storageModes(t, func(t *testing.T, primary bool) {
		s, pool, probe := probedService(t, primary)
		store := pgtest.Store(t, pool)
		th, err := s.InstallStarter(context.Background(), store, "")
		if err != nil {
			t.Fatal(err)
		}
		index := doc(t, s, store, th.ID, "templates/index.json")
		winner := `{"sections":{"hero":{"type":"hero","settings":{"heading":"Winner"}}},"order":["hero"]}`
		loser := strings.Replace(merchantIndex, "Ours", uuid.NewString(), 1)
		var raced error
		probe.during = func(call int) {
			if call != 1 {
				return
			}
			c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _, raced = s.Save(c, store, th.ID, []Change{{Path: index.Path, Content: []byte(winner), ExpectedSHA256: index.SHA256}})
		}
		_, _, err = s.Save(probe.ctx(store), store, th.ID, []Change{{Path: index.Path, Content: []byte(loser), ExpectedSHA256: index.SHA256}})
		if raced != nil {
			t.Fatalf("the concurrent save waited for a validation: %v", raced)
		}
		var conflict *ConflictError
		if !errors.As(err, &conflict) || conflict.Files[0].Path != index.Path || conflict.Files[0].Current != hexSum(sumOf([]byte(winner))) {
			t.Fatalf("stale save: %v", err)
		}
		if primary {
			var staged bool
			if err := pool.QueryRow(t.Context(), `SELECT EXISTS(SELECT FROM theme_content_objects WHERE sha256=$1)`, sumOf([]byte(loser))).Scan(&staged); err != nil || staged {
				t.Fatalf("stale snapshot staged after the winning save: %v", err)
			}
		}
		if got := body(t, s, store, th.ID, index.Path); got != winner {
			t.Fatalf("stored %s", got)
		}
		if v, _ := themeVersion(t, pool, store, th.ID); v != th.Version+1 {
			t.Fatalf("version %d after one winning save from %d", v, th.Version)
		}
	})
}

// A save overtaken by a save of another file is validated again on the
// theme that now exists and keeps both changes.
func TestSaveRacedOnOtherFileRevalidates(t *testing.T) {
	storageModes(t, func(t *testing.T, primary bool) {
		s, pool, probe := probedService(t, primary)
		store := pgtest.Store(t, pool)
		th, err := s.InstallStarter(context.Background(), store, "")
		if err != nil {
			t.Fatal(err)
		}
		index := doc(t, s, store, th.ID, "templates/index.json")
		contact := `{"sections":{"main":{"type":"main-page"}},"order":["main"]}`
		var raced error
		probe.during = func(call int) {
			if call != 1 {
				return
			}
			c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _, raced = s.Save(c, store, th.ID, []Change{{Path: "templates/page.contact.json", Content: []byte(contact)}})
		}
		saved, _, err := s.Save(probe.ctx(store), store, th.ID, []Change{{Path: index.Path, Content: []byte(merchantIndex), ExpectedSHA256: index.SHA256}})
		if raced != nil {
			t.Fatalf("the concurrent save waited for a validation: %v", raced)
		}
		if err != nil {
			t.Fatal(err)
		}
		if probe.calls != 2 {
			t.Fatalf("%d validations; the overtaken candidate must be validated again", probe.calls)
		}
		if saved.Version != th.Version+2 || body(t, s, store, th.ID, index.Path) != merchantIndex || body(t, s, store, th.ID, "templates/page.contact.json") != contact {
			t.Fatalf("a change was lost: version %d", saved.Version)
		}
	})
}

// A failed validation, or a request cancelled after validation, writes nothing.
func TestSaveWritesNothingWithoutValidatedCommit(t *testing.T) {
	s, pool, probe := probedService(t, false)
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(context.Background(), store, "")
	if err != nil {
		t.Fatal(err)
	}
	index := doc(t, s, store, th.ID, "templates/index.json")
	version, revisions := themeVersion(t, pool, store, th.ID)
	unchanged := func(what string) {
		t.Helper()
		if v, r := themeVersion(t, pool, store, th.ID); v != version || r != revisions || body(t, s, store, th.ID, index.Path) != string(index.Content) {
			t.Fatalf("%s wrote: version %d→%d, revisions %d→%d", what, version, v, revisions, r)
		}
	}
	_, _, err = s.Save(probe.ctx(store), store, th.ID, []Change{{Path: index.Path, Content: []byte(`{"sections":{"x":{"type":"nope"}},"order":["x"]}`), ExpectedSHA256: index.SHA256}})
	var invalid *InvalidError
	if !errors.As(err, &invalid) {
		t.Fatalf("invalid save: %v", err)
	}
	unchanged("an invalid save")

	ctx, cancel := context.WithCancel(probe.ctx(store))
	probe.after = func(context.Context, int) { cancel() }
	if _, _, err = s.Save(ctx, store, th.ID, []Change{{Path: index.Path, Content: []byte(merchantIndex), ExpectedSHA256: index.SHA256}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled save: %v", err)
	}
	unchanged("a cancelled save")
	probe.verify(t, "Save")
}

func TestUpdateValidatesWithoutLocks(t *testing.T) {
	storageModes(t, func(t *testing.T, primary bool) {
		s, pool, probe := probedService(t, primary)
		next := newerStarter(t, pool, "2.0.0", nil)
		newer := New(Deps{DB: pool, Assets: s.deps.Assets, ContentObjects: s.deps.ContentObjects, Starter: next})
		store := pgtest.Store(t, pool)
		live, err := s.InstallStarter(context.Background(), store, "")
		if err != nil {
			t.Fatal(err)
		}
		index := doc(t, s, store, live.ID, "templates/index.json")
		// The source is edited while the update validates: the copy must be
		// built from the edited source, never from the stale one.
		var raced error
		probe.during = func(call int) {
			if call != 1 {
				return
			}
			c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _, raced = s.Save(c, store, live.ID, []Change{{Path: index.Path, Content: []byte(merchantIndex), ExpectedSHA256: index.SHA256}})
		}
		report, err := newer.Update(probe.ctx(store), store, live.ID)
		if raced != nil {
			t.Fatalf("the source save waited for the update's validation: %v", raced)
		}
		if err != nil {
			t.Fatal(err)
		}
		probe.verify(t, "Update")
		if got := body(t, newer, store, report.Theme.ID, index.Path); got != merchantIndex {
			t.Fatalf("the update copied a stale source: %s", got)
		}
	})
}

func TestRestoreValidatesWithoutLocks(t *testing.T) {
	storageModes(t, func(t *testing.T, primary bool) {
		s, pool, probe := probedService(t, primary)
		store := pgtest.Store(t, pool)
		th, err := s.InstallStarter(context.Background(), store, "")
		if err != nil {
			t.Fatal(err)
		}
		var revision uuid.UUID
		if err = pool.QueryRow(context.Background(), `SELECT id FROM theme_revisions WHERE theme_id=$1`, th.ID).Scan(&revision); err != nil {
			t.Fatal(err)
		}
		restored, err := s.Restore(probe.ctx(store), store, revision, "Recovered")
		if err != nil {
			t.Fatal(err)
		}
		probe.verify(t, "Restore")
		if restored.Role != "unpublished" || body(t, s, store, restored.ID, "layout/theme.liquid") == "" {
			t.Fatalf("restored %+v", restored)
		}
	})
}
