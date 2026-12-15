package themes

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func contentCount(t *testing.T, s *Service) int {
	t.Helper()
	var n int
	if err := s.deps.DB.QueryRow(t.Context(), "SELECT count(*) FROM theme_content_objects").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Count both storage boundaries: rolling back metadata cannot undo a PUT.
func stagedFiles(t *testing.T, root string) int {
	t.Helper()
	count := 0
	if err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			count++
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return count
}

func assertNoStaging(t *testing.T, s *Service, root string) func() {
	t.Helper()
	files, rows := stagedFiles(t, root), contentCount(t, s)
	return func() {
		t.Helper()
		if afterFiles, afterRows := stagedFiles(t, root), contentCount(t, s); afterFiles != files || afterRows != rows {
			t.Fatalf("staged files %d -> %d, metadata rows %d -> %d", files, afterFiles, rows, afterRows)
		}
	}
}

func TestFullLibraryImportStagesNothing(t *testing.T) {
	s := catalogTestService(t)
	root := t.TempDir()
	s.deps.ContentObjects = assetstore.NewDirectoryThemeObjects(root)
	store := pgtest.Store(t, s.deps.DB)
	if _, err := s.deps.DB.Exec(t.Context(), `INSERT INTO themes(name,role) SELECT 'draft','unpublished' FROM generate_series(1,$1::int)`, MaxThemesPerStore); err != nil {
		t.Fatal(err)
	}
	verify := assertNoStaging(t, s, root)
	_, err := s.ImportZIP(t.Context(), store, uuid.New(), "draft", zipTheme(t, officialFixture("local import")))
	if !errors.Is(err, ErrLibraryFull) {
		t.Fatal(err)
	}
	verify()
}

func TestUploadAdmissionIsIndependentAcrossDatabases(t *testing.T) {
	s := catalogTestService(t)
	store := pgtest.Store(t, s.deps.DB)
	peer, other := peerService(t, s)
	_, release, err := s.AdmitUpload(t.Context(), store)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, _, err = s.AdmitUpload(t.Context(), store); !errors.Is(err, ErrUploadQuota) {
		t.Fatalf("concurrent upload: %v", err)
	}
	_, done, err := peer.AdmitUpload(t.Context(), other)
	if err != nil {
		t.Fatalf("peer admission: %v", err)
	}
	defer done()
}

func TestRejectedForeignSaveStagesNothing(t *testing.T) {
	s := catalogTestService(t)
	root := t.TempDir()
	s.deps.ContentObjects = assetstore.NewDirectoryThemeObjects(root)
	a := pgtest.Store(t, s.deps.DB)
	peer, b := peerService(t, s)
	th, err := s.ImportZIP(t.Context(), a, uuid.New(), "A", zipTheme(t, officialFixture("A")))
	if err != nil {
		t.Fatal(err)
	}
	verify := assertNoStaging(t, s, root)
	var changes []Change
	for i := range 100 {
		changes = append(changes, Change{Path: fmt.Sprintf("snippets/new%d.liquid", i), Content: []byte(fmt.Sprint(i))})
	}
	_, _, err = peer.Save(t.Context(), b, th.ID, changes)
	if !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	verify()
}

func TestInvalidSaveStagesNothing(t *testing.T) {
	s := catalogTestService(t)
	root := t.TempDir()
	s.deps.ContentObjects = assetstore.NewDirectoryThemeObjects(root)
	store := pgtest.Store(t, s.deps.DB)
	th, err := s.ImportZIP(t.Context(), store, uuid.New(), "A", zipTheme(t, officialFixture("A")))
	if err != nil {
		t.Fatal(err)
	}
	verify := assertNoStaging(t, s, root)
	_, _, err = s.Save(t.Context(), store, th.ID, []Change{{Path: "templates/page.invalid.json", Content: []byte("{")}})
	var invalid *InvalidError
	if !errors.As(err, &invalid) {
		t.Fatal(err)
	}
	verify()
}

func seedWriteBudget(t *testing.T, s *Service, store uuid.UUID, objects, bytes int64) {
	t.Helper()
	_, err := s.deps.DB.Exec(t.Context(), `INSERT INTO theme_write_limits(budget_day,objects_used,bytes_used) VALUES((now() AT TIME ZONE 'UTC')::date,$1,$2)
 ON CONFLICT(singleton) DO UPDATE SET budget_day=EXCLUDED.budget_day,objects_used=EXCLUDED.objects_used,bytes_used=EXCLUDED.bytes_used`, objects, bytes)
	if err != nil {
		t.Fatal(err)
	}
}

func TestBudgetExhaustedAllowsExistingHashes(t *testing.T) {
	s := catalogTestService(t)
	store := pgtest.Store(t, s.deps.DB)
	th, err := s.ImportZIP(t.Context(), store, uuid.New(), "A", zipTheme(t, officialFixture("existing")))
	if err != nil {
		t.Fatal(err)
	}
	for _, limit := range []struct {
		name string
		n, b int64
	}{{"count", 20000, 0}, {"bytes", 0, 1 << 30}} {
		t.Run(limit.name, func(t *testing.T) {
			seedWriteBudget(t, s, store, limit.n, limit.b)
			before := contentCount(t, s)
			changes := []Change{{Path: "snippets/new.liquid", Content: []byte("unique")}, {Path: "snippets/copied.liquid", Content: []byte("existing")}}
			_, _, err := s.Save(t.Context(), store, th.ID, changes)
			var budget *WriteBudgetError
			if !errors.As(err, &budget) || contentCount(t, s) != before {
				t.Fatalf("over-budget batch: %v", err)
			}
			if _, _, err := s.Save(t.Context(), store, th.ID, []Change{{Path: "snippets/" + limit.name + ".liquid", Content: []byte("existing")}}); err != nil {
				t.Fatalf("existing hash: %v", err)
			}
		})
	}
	if _, err := s.deps.DB.Exec(t.Context(), `UPDATE theme_write_limits SET budget_day=budget_day-1 WHERE true`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Save(t.Context(), store, th.ID, []Change{{Path: "snippets/new.liquid", Content: []byte("unique")}}); err != nil {
		t.Fatalf("new UTC day: %v", err)
	}
}

func TestConcurrentSaveBudget(t *testing.T) {
	s := catalogTestService(t)
	store := pgtest.Store(t, s.deps.DB)
	th, err := s.ImportZIP(t.Context(), store, uuid.New(), "A", zipTheme(t, officialFixture("fixture")))
	if err != nil {
		t.Fatal(err)
	}
	seedWriteBudget(t, s, store, 19999, (1<<30)-1)
	other := New(s.deps)
	start := make(chan struct{})
	results := make(chan error, 2)
	for i, service := range []*Service{s, other} {
		go func() {
			<-start
			_, _, err := service.Save(t.Context(), store, th.ID, []Change{{Path: fmt.Sprintf("snippets/%d.liquid", i), Content: []byte(fmt.Sprint(i))}})
			results <- err
		}()
	}
	before := contentCount(t, s)
	close(start)
	first, second := <-results, <-results
	var budget *WriteBudgetError
	if !errors.As(errors.Join(first, second), &budget) || (first == nil) == (second == nil) || contentCount(t, s) != before+1 {
		t.Fatalf("concurrent saves: %v, %v", first, second)
	}
}

func TestCLIAndImportShareSaveBudget(t *testing.T) {
	s := catalogTestService(t)
	store := pgtest.Store(t, s.deps.DB)
	seedWriteBudget(t, s, store, 19999, 0)
	body := []byte("CLI transfer")
	entry, err := themedev.Describe("snippets/cli.liquid", body)
	if err != nil {
		t.Fatal(err)
	}
	req := PrepareUpload{OperationID: uuid.New(), UnpublishedName: "CLI", Files: []themedev.Entry{entry}, Runtime: themedev.LocalRuntime()}
	req.Digest, err = themedev.Digest(req.Files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PrepareUpload(t.Context(), store, req); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.UploadBlob(t.Context(), store, req.OperationID, entry.SHA256, body); err != nil {
			t.Fatal(err)
		}
	}
	before := contentCount(t, s)
	_, err = s.ImportZIP(t.Context(), store, uuid.New(), "ZIP", zipTheme(t, officialFixture("new import")))
	var budget *WriteBudgetError
	if !errors.As(err, &budget) || contentCount(t, s) != before {
		t.Fatalf("ZIP after CLI exhausted the shared budget: %v", err)
	}
	peer, other := peerService(t, s)
	if _, err := peer.ImportZIP(t.Context(), other, uuid.New(), "ZIP", zipTheme(t, officialFixture("other store"))); err != nil {
		t.Fatalf("independent budget: %v", err)
	}
}

type saveCommitGateKey struct{}

type saveCommitGate struct {
	staged  chan struct{}
	release chan struct{}
}

type saveCommitTracer struct{}

func (saveCommitTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, query pgx.TraceQueryStartData) context.Context {
	gate, ok := ctx.Value(saveCommitGateKey{}).(saveCommitGate)
	if !ok || !strings.HasPrefix(query.SQL, "-- name: LockThemeStore ") {
		return ctx
	}
	select {
	case gate.staged <- struct{}{}:
	case <-gate.release: // A retry after the gate opened can proceed.
		return ctx
	case <-ctx.Done():
		return ctx
	}
	select {
	case <-gate.release:
	case <-ctx.Done():
	}
	return ctx
}

func (saveCommitTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Both saves validate and stage against the same version. Pause them before
// the commit query, then let the winner finish before the loser can acquire the lock.
func TestLateSaveConflictIsBudgetedAndCollected(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	s := catalogTestService(t)
	root := t.TempDir()
	s.deps.ContentObjects = assetstore.NewDirectoryThemeObjects(root)
	db := s.deps.DB
	cfg := db.Config()
	cfg.ConnConfig.Tracer = saveCommitTracer{}
	saveDB, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(saveDB.Close)
	s.deps.DB = saveDB
	store := pgtest.Store(t, db)
	th, err := s.ImportZIP(ctx, store, uuid.New(), "draft", zipTheme(t, officialFixture("initial")))
	if err != nil {
		t.Fatal(err)
	}
	stage := func(changes ...Change) (chan<- struct{}, <-chan error) {
		t.Helper()
		gate := saveCommitGate{staged: make(chan struct{}), release: make(chan struct{})}
		done := make(chan error, 1)
		go func() {
			_, _, err := s.Save(context.WithValue(ctx, saveCommitGateKey{}, gate), store, th.ID, changes)
			done <- err
		}()
		select {
		case <-gate.staged:
		case err := <-done:
			t.Fatalf("save returned before staging completed: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return gate.release, done
	}
	spent := func() (int, int) {
		t.Helper()
		var n, b int
		if err := db.QueryRow(ctx, `SELECT objects_used,bytes_used FROM theme_write_limits WHERE true`).Scan(&n, &b); err != nil {
			t.Fatal(err)
		}
		return n, b
	}
	shared := []byte("committed shared body")
	winnerBody := []byte("winner")
	orphan := []byte("late conflict")
	releaseWinner, winner := stage(Change{Path: "snippets/race.liquid", Content: winnerBody}, Change{Path: "snippets/shared.liquid", Content: shared})
	beforeN, beforeBytes := spent()
	releaseLoser, loser := stage(Change{Path: "snippets/race.liquid", Content: orphan}, Change{Path: "snippets/also-shared.liquid", Content: shared})
	close(releaseWinner)
	if err := <-winner; err != nil {
		t.Fatalf("winning save: %v", err)
	}
	close(releaseLoser)
	var conflict *ConflictError
	if err := <-loser; !errors.As(err, &conflict) {
		t.Fatalf("late save: %v", err)
	}
	if n, b := spent(); n != beforeN+1 || b != beforeBytes+len(orphan) {
		t.Fatalf("late save charged %d objects and %d bytes", n-beforeN, b-beforeBytes)
	}
	ref := assetstore.NewThemeObjectRef(assetstore.ThemeFile, orphan)
	if err := db.QueryRow(ctx, `SELECT id FROM theme_content_objects WHERE sha256=$1 AND verified AND NOT retiring AND protected_until>now()`, sumOf(orphan)).Scan(&ref.Generation); err != nil {
		t.Fatal(err)
	}
	objects := assetstore.NewDirectoryThemeObjects(root)
	if ok, err := objects.Present(ctx, ref); err != nil || !ok {
		t.Fatalf("expected staged orphan: %v", err)
	}
	// Jobs calls this fixture while its second batch is inside Delete. A
	// normal edit must take the shared writer lock and commit before Delete
	// can finish, even though GC has already claimed multiple pages.
	writeDuringGC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if _, _, err := s.Save(writeCtx, store, th.ID, []Change{{Path: "snippets/during-gc.liquid", Content: []byte("during GC")}}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer writeDuringGC.Close()
	// Jobs owns deletion. Run it in a separate process against these exact
	// generations so the API tests do not import the Jobs service internals.
	cmd := exec.CommandContext(ctx, "go", "test", "tabcommerce.io/jobs/internal/modules/themegc/testdata/conflict", "-run", "^TestCollectStagedConflict$", "-count=1")
	cmd.Env = append(os.Environ(), "THEME_CONFLICT_SAVE="+writeDuringGC.URL, "THEME_CONFLICT_DSN="+db.Config().ConnString(), "THEME_CONFLICT_OBJECTS="+root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("reclaimer: %v\n%s", err, out)
	}
	if ok, err := objects.Present(ctx, ref); err != nil || ok {
		t.Fatalf("expired object still present: %v", err)
	}
	var exists bool
	if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM theme_content_objects WHERE id=$1)`, ref.Generation).Scan(&exists); err != nil || exists {
		t.Fatalf("expired metadata still present: %v", err)
	}
	if body(t, s, store, th.ID, "snippets/during-gc.liquid") != "during GC" {
		t.Fatal("save did not complete during GC")
	}
	// Force fresh reads after collection; a process cache could mask deletion.
	s.deps.ContentObjects = assetstore.NewDirectoryThemeObjects(root)
	if body(t, s, store, th.ID, "snippets/shared.liquid") != string(shared) || body(t, s, store, th.ID, "snippets/race.liquid") != string(winnerBody) {
		t.Fatal("winner or shared hash lost")
	}
}
