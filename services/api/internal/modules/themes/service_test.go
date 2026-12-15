package themes

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/starter"
)

func newService(t *testing.T) (*Service, *pgxpool.Pool) {
	pool := pgtest.Pool(t)
	return New(Deps{DB: pool, Assets: assetstore.Dir{Root: filepath.Join(t.TempDir(), "assets")}}), pool
}

// A second service and database model a separately installed store.
func peerService(t *testing.T, s *Service) (*Service, uuid.UUID) {
	t.Helper()
	deps := s.deps
	deps.DB = pgtest.IsolatedPool(t)
	return New(deps), pgtest.Store(t, deps.DB)
}

func doc(t *testing.T, s *Service, store, id uuid.UUID, path string) Document {
	t.Helper()
	_, docs, err := s.Documents(context.Background(), store, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		if d.Path == path {
			return d
		}
	}
	t.Fatalf("%s not found", path)
	return Document{}
}

func TestInstallStarterFirstThemeIsLive(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)

	first, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.InstallStarter(ctx, store, "Second")
	if err != nil {
		t.Fatal(err)
	}
	if first.Role != "main" || second.Role != "unpublished" || first.Name != "Base" {
		t.Fatalf("roles = %s/%s name %q", first.Role, second.Role, first.Name)
	}
	_, files, err := s.Get(ctx, store, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	var assets int
	for _, f := range files {
		if strings.HasPrefix(f.Path, "assets/") {
			assets++
			if _, err := s.deps.Assets.Path(f.SHA256); err != nil {
				t.Fatalf("asset %s missing from the asset store: %v", f.Path, err)
			}
		}
	}
	if assets == 0 || len(files) < 20 {
		t.Fatalf("manifest has %d files, %d assets", len(files), assets)
	}
}

func TestSaveComparesEveryFileAndValidates(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	index := doc(t, s, store, th.ID, "templates/index.json")

	// Stale hash → conflict, nothing written.
	_, _, err = s.Save(ctx, store, th.ID, []Change{{Path: "templates/index.json", Content: []byte(`{"sections":{},"order":[]}`), ExpectedSHA256: strings.Repeat("0", 64)}})
	var conflict *ConflictError
	if !errors.As(err, &conflict) || conflict.Files[0].Current != index.SHA256 {
		t.Fatalf("want conflict, got %v", err)
	}

	// Unknown section type → invalid, nothing written.
	_, _, err = s.Save(ctx, store, th.ID, []Change{{Path: "templates/index.json", Content: []byte(`{"sections":{"x":{"type":"nope"}},"order":["x"]}`), ExpectedSHA256: index.SHA256}})
	var invalid *InvalidError
	if !errors.As(err, &invalid) || !strings.Contains(invalid.Issues[0].Message, `"nope"`) {
		t.Fatalf("want invalid, got %v", err)
	}

	// Creating a file expects no current hash.
	saved, manifest, err := s.Save(ctx, store, th.ID, []Change{
		{Path: "templates/index.json", Content: []byte(`{"sections":{"hero":{"type":"hero"}},"order":["hero"]}`), ExpectedSHA256: index.SHA256},
		{Path: "templates/page.contact.json", Content: []byte(`{"sections":{"main":{"type":"main-page"}},"order":["main"]}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Version != th.Version+1 {
		t.Fatalf("version = %d", saved.Version)
	}
	found := false
	for _, f := range manifest {
		found = found || f.Path == "templates/page.contact.json"
	}
	if !found {
		t.Fatal("new template missing from manifest")
	}
	if got := doc(t, s, store, th.ID, "templates/index.json"); !strings.Contains(string(got.Content), `"hero"`) {
		t.Fatalf("index = %s", got.Content)
	}
	// Assets are not editable here.
	if _, _, err := s.Save(ctx, store, th.ID, []Change{{Path: "assets/base.css", Content: []byte(`x`)}}); !errors.As(err, &invalid) {
		t.Fatalf("asset write accepted: %v", err)
	}
}

// Two editors save the same file from the same starting hash: exactly one wins.
func TestConcurrentSavesOfOneFileConflict(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	index := doc(t, s, store, th.ID, "templates/index.json")
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body, _ := json.Marshal(map[string]any{"sections": map[string]any{"hero": map[string]any{"type": "hero", "settings": map[string]any{"heading": i}}}, "order": []string{"hero"}})
			_, _, errs[i] = s.Save(ctx, store, th.ID, []Change{{Path: "templates/index.json", Content: body, ExpectedSHA256: index.SHA256}})
		}(i)
	}
	wg.Wait()
	wins := 0
	for _, err := range errs {
		var conflict *ConflictError
		switch {
		case err == nil:
			wins++
		case !errors.As(err, &conflict):
			t.Fatalf("unexpected error %v", err)
		}
	}
	if wins != 1 {
		t.Fatalf("%d saves won", wins)
	}
}

func TestCopyPublishAndDelete(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	live, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	draft, err := s.Copy(ctx, store, live.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if draft.Role != "unpublished" || draft.Name != "Copy of Base" {
		t.Fatalf("copy = %+v", draft)
	}
	// Editing the copy leaves the live theme alone.
	index := doc(t, s, store, draft.ID, "templates/index.json")
	if _, _, err := s.Save(ctx, store, draft.ID, []Change{{Path: "templates/index.json", Content: []byte(`{"sections":{},"order":[]}`), ExpectedSHA256: index.SHA256}}); err != nil {
		t.Fatal(err)
	}
	if doc(t, s, store, live.ID, "templates/index.json").SHA256 != index.SHA256 {
		t.Fatal("saving the copy changed the live theme")
	}

	if err := s.Delete(ctx, store, live.ID); !errors.Is(err, ErrDeleteMain) {
		t.Fatalf("deleting main: %v", err)
	}
	// Publish with a stale expectation is refused.
	other := uuid.New()
	if _, err := publishReviewed(t, s, ctx, store, draft.ID, &other); !errors.Is(err, ErrPublicationChanged) {
		t.Fatalf("stale publish: %v", err)
	}
	published, err := publishReviewed(t, s, ctx, store, draft.ID, &live.ID)
	if err != nil || published.Role != "main" {
		t.Fatalf("publish: %+v %v", published, err)
	}
	// Publishing the original retains the copy as the previous publication.
	if _, err := publishReviewed(t, s, ctx, store, live.ID, &draft.ID); err != nil {
		t.Fatal(err)
	}

	if err := s.Delete(ctx, store, draft.ID); err != nil {
		t.Fatal(err)
	}
	list, _ := s.List(ctx, store)
	if len(list) != 1 || list[0].ID != live.ID || list[0].Role != "main" {
		t.Fatalf("library = %+v", list)
	}
}

func TestStoresCannotReachEachOthersThemes(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	a := pgtest.Store(t, pool)
	peer, b := peerService(t, s)
	th, err := s.InstallStarter(ctx, a, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := peer.Get(ctx, b, th.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
	if _, _, err := peer.Save(ctx, b, th.ID, []Change{{Path: "templates/x.json", Content: []byte(`{"sections":{},"order":[]}`)}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("save: %v", err)
	}
	if _, err := peer.Copy(ctx, b, th.ID, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("copy: %v", err)
	}
	if _, err := publishReviewed(t, peer, ctx, b, th.ID, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("publish: %v", err)
	}
}

// Saving the live theme announces the new version on commit.
func TestSavingLiveThemeNotifies(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "LISTEN theme_changed"); err != nil {
		t.Fatal(err)
	}
	index := doc(t, s, store, th.ID, "templates/index.json")
	saved, _, err := s.Save(ctx, store, th.ID, []Change{{Path: "templates/index.json", Content: []byte(`{"sections":{},"order":[]}`), ExpectedSHA256: index.SHA256}})
	if err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for {
		n, err := conn.Conn().WaitForNotification(waitCtx)
		if err != nil {
			t.Fatalf("no notification: %v", err)
		}
		var payload struct {
			StoreID uuid.UUID `json:"store_id"`
			ThemeID uuid.UUID `json:"theme_id"`
			Version int64     `json:"version"`
		}
		if json.Unmarshal([]byte(n.Payload), &payload) == nil && payload.StoreID == store {
			if payload.ThemeID != th.ID || payload.Version != saved.Version {
				t.Fatalf("payload = %+v", payload)
			}
			return
		}
	}
}

// releaseOf returns the starter release a theme was installed from: its
// digest, version and manifest (path → hex sha256).
func releaseOf(t *testing.T, pool *pgxpool.Pool, store, themeID uuid.UUID) ([]byte, string, map[string]string) {
	t.Helper()
	ctx := context.Background()
	var digest []byte
	var version string
	if err := pool.QueryRow(ctx, `SELECT r.digest, r.version FROM themes t JOIN starter_releases r ON r.digest = t.starter_release
		WHERE t.id = $1`, themeID).Scan(&digest, &version); err != nil {
		t.Fatalf("theme release: %v", err)
	}
	rows, err := pool.Query(ctx, `SELECT path, encode(sha256, 'hex') FROM starter_release_files WHERE digest = $1`, digest)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	manifest := map[string]string{}
	for rows.Next() {
		var path, sum string
		if err := rows.Scan(&path, &sum); err != nil {
			t.Fatal(err)
		}
		manifest[path] = sum
	}
	return digest, version, manifest
}

func TestInstallStarterRecordsRelease(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	_, version, manifest := releaseOf(t, pool, store, th.ID)
	if version != starter.Version {
		t.Fatalf("release version %q, want %q", version, starter.Version)
	}
	_, files, err := s.Get(ctx, store, th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest) != len(files) {
		t.Fatalf("release has %d files, theme %d", len(manifest), len(files))
	}
	for _, f := range files {
		if manifest[f.Path] != f.SHA256 {
			t.Fatalf("%s: release %q, theme %q", f.Path, manifest[f.Path], f.SHA256)
		}
	}
}

func TestCopyInheritsStarterRelease(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	live, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	draft, err := s.Copy(ctx, store, live.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	a, _, _ := releaseOf(t, pool, store, live.ID)
	b, _, _ := releaseOf(t, pool, store, draft.ID)
	if string(a) != string(b) {
		t.Fatal("the copy lost its starter release")
	}
}

// Merchant edits change the theme, never its base.
func TestEditsKeepStarterBase(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	live, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	draft, err := s.Copy(ctx, store, live.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	index := doc(t, s, store, live.ID, "templates/index.json")
	if _, _, err := s.Save(ctx, store, live.ID, []Change{{Path: "templates/index.json", Content: []byte(`{"sections":{},"order":[]}`), ExpectedSHA256: index.SHA256}}); err != nil {
		t.Fatal(err)
	}

	if err := s.Delete(ctx, store, draft.ID); err != nil {
		t.Fatal(err)
	}
	_, _, manifest := releaseOf(t, pool, store, live.ID)
	if manifest["templates/index.json"] != index.SHA256 {
		t.Fatalf("base index.json is %q, installed %q", manifest["templates/index.json"], index.SHA256)
	}
	if doc(t, s, store, live.ID, "templates/index.json").SHA256 == index.SHA256 {
		t.Fatal("the save did not change the theme")
	}
}

// The first installs of a new starter build race to record its release; all
// of them succeed and share one manifest.
func TestConcurrentInstallsShareRelease(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	// A starter build this database has never seen.
	files["snippets/price.liquid"] = append(append([]byte{}, files["snippets/price.liquid"]...), []byte("{% comment %}"+uuid.NewString()+"{% endcomment %}\n")...)
	digest := starter.Digest(files)
	// Registered before the stores, so it runs after their themes are gone.
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM starter_releases WHERE digest = $1`, digest)
	})
	stores := make([]uuid.UUID, 4)
	for i := range stores {
		stores[i] = pgtest.Store(t, pool)
	}
	themes := make([]Theme, len(stores))
	errs := make([]error, len(stores))
	var wg sync.WaitGroup
	for i := range stores {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			themes[i], errs[i] = s.install(ctx, stores[i], "Atelier", "test", files)
		}(i)
	}
	wg.Wait()
	for i := range stores {
		if errs[i] != nil {
			t.Fatalf("install %d: %v", i, errs[i])
		}
		d, version, manifest := releaseOf(t, pool, stores[i], themes[i].ID)
		if string(d) != string(digest) || version != "test" || len(manifest) != len(files) {
			t.Fatalf("store %d: release %x %q with %d files", i, d, version, len(manifest))
		}
	}
}

func publishReviewed(t *testing.T, s *Service, ctx context.Context, store, id uuid.UUID, expected *uuid.UUID) (Theme, error) {
	t.Helper()
	review, e := s.PublicationReview(ctx, store, id, uuid.Nil)
	if e != nil {
		return Theme{}, e
	}
	req := review.Request(uuid.New(), true)
	req.ExpectedMainThemeID = expected
	if _, e = s.PublishRevision(ctx, store, id, req); e != nil {
		return Theme{}, e
	}
	th, _, e := s.Get(ctx, store, id)
	return th, e
}
