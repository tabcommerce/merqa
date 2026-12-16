package bootstrap

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestThemeObjectAndCatalogAuthority(t *testing.T) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	peerDB := pgtest.IsolatedPool(t)
	store, other := pgtest.Store(t, db), pgtest.Store(t, peerDB)
	root := t.TempDir()
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	public := filepath.Join(root, "public")
	sc := &svc.ServiceContext{DB: db, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Assets: assetstore.Dir{Root: public}, ThemeObjects: assetstore.NewDirectoryThemeObjects(filepath.Join(root, "private")),
		SealingKey: key, StorefrontPublicKey: key.Public(),
		Config: svc.Config{Environment: "development", PreviewOrigin: "https://{token}.preview.test", CatalogEnabled: true,
			ThemeObjects: assetstore.ThemeObjectConfig{Mode: "primary"}}}
	router := newRouter(sc)
	peerSC := *sc
	peerSC.DB = peerDB
	peerRouter := newRouter(&peerSC)
	m := NewModules(sc)
	peerModules := NewModules(&peerSC)
	member := func(store uuid.UUID, role string) string {
		t.Helper()
		m, db := m, db
		if store == other {
			m, db = peerModules, peerDB
		}
		user, session, err := signUpVerified(ctx, m, db, "Authority", uuid.NewString()+"@example.test", "catalog-fixture-password")
		if err != nil {
			t.Fatal(err)
		}
		if role == "owner" {
			if _, err := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user.ID); err != nil {
				t.Fatal(err)
			}
		} else {
			if _, err := db.Exec(ctx, `INSERT INTO team_members(user_id,role) VALUES($1,$2)`, user.ID, role); err != nil {
				t.Fatal(err)
			}
		}
		return session.Token
	}
	owner := member(store, "owner")
	reader := member(store, "staff")
	foreign := member(other, "owner")
	call := func(method, url string, id uuid.UUID, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, url, bytes.NewBufferString(body))
		req.Header.Set(identity.StoreHeader, id.String())
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: token})
		w := httptest.NewRecorder()
		if id == other {
			peerRouter.ServeHTTP(w, req)
		} else {
			router.ServeHTTP(w, req)
		}
		return w
	}
	if r := call("GET", "/api/v1/theme-catalog", store, reader, ""); r.Code != 503 || !bytes.Contains(r.Body.Bytes(), []byte("theme_catalog_unavailable")) {
		t.Fatalf("read catalog with themes.read: %d %s", r.Code, r.Body.String())
	}
	for _, tc := range []struct {
		id          uuid.UUID
		token, want string
	}{
		{store, reader, `"catalog_enabled":true`}, {other, foreign, `"catalog_enabled":true`},
	} {
		r := call("GET", "/api/v1/themes/capabilities", tc.id, tc.token, "")
		if r.Code != 200 || !bytes.Contains(r.Body.Bytes(), []byte(tc.want)) || !bytes.Contains(r.Body.Bytes(), []byte(`"development_enabled":false`)) {
			t.Fatalf("store capabilities: %d %s", r.Code, r.Body.String())
		}
	}
	entry := uuid.NewString()
	body := fmt.Sprintf(`{"operation_id":%q,"release_id":%q,"generation":1}`, uuid.New(), uuid.New())
	if r := call("GET", "/api/v1/theme-catalog", other, foreign, ""); r.Code != 503 {
		t.Fatalf("second store catalog: %d %s", r.Code, r.Body.String())
	}
	if r := call("POST", "/api/v1/theme-catalog/"+entry+"/install", store, reader, body); r.Code != 403 {
		t.Fatalf("read-only member install: %d %s", r.Code, r.Body.String())
	}
	if r := call("POST", "/api/ops/v1/themes", store, owner, `{"handle":"rogue","name":"Unauthorised","image_url":"","demo_url":"","description":"","reason":"Create catalog entry"}`); r.Code != 404 {
		t.Fatalf("merchant crossed Ops boundary: %d %s", r.Code, r.Body.String())
	}
	th, err := m.Themes.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	var revision uuid.UUID
	if err := db.QueryRow(ctx, `SELECT id FROM theme_revisions WHERE theme_id=$1`, th.ID).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	private, err := m.Themes.RevisionFile(ctx, store, revision, "DESIGN.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(public, fmt.Sprintf("%x", sha256.Sum256(private)))); !os.IsNotExist(err) {
		t.Fatalf("development document is present in public assets: %v", err)
	}
	if r := call("GET", "/api/v1/themes/code/revisions/"+revision.String()+"/file?path=DESIGN.md", other, foreign, ""); r.Code != 404 {
		t.Fatalf("foreign revision read: %d %s", r.Code, r.Body.String())
	}
}

func TestThemeCatalogOpenWhenAllowlistEmpty(t *testing.T) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	root := t.TempDir()
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sc := &svc.ServiceContext{
		DB: db, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Assets: assetstore.Dir{Root: filepath.Join(root, "public")}, ThemeObjects: assetstore.NewDirectoryThemeObjects(filepath.Join(root, "private")),
		SealingKey: key, StorefrontPublicKey: key.Public(),
		Config: svc.Config{Environment: "development", PreviewOrigin: "https://{token}.preview.test", CatalogEnabled: true,
			ThemeObjects: assetstore.ThemeObjectConfig{Mode: "primary"}},
	}
	router := newRouter(sc)
	m := NewModules(sc)
	user, session, err := signUpVerified(ctx, m, db, "OpenCatalog", uuid.NewString()+"@example.test", "catalog-fixture-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user.ID); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/themes/capabilities", nil)
	req.Header.Set(identity.StoreHeader, store.String())
	req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: session.Token})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte(`"catalog_enabled":true`)) {
		t.Fatalf("expected catalog_enabled=true when allowlist empty: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/theme-catalog", nil)
	req.Header.Set(identity.StoreHeader, store.String())
	req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: session.Token})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 503 {
		t.Fatalf("expected unavailable without a signed directory: %d %s", rec.Code, rec.Body.String())
	}
}

func TestThemeSnapshotReadIsolationAndMetadata(t *testing.T) {
	t.Run("primary", func(t *testing.T) { testSnapshotRead(t, true) })
	t.Run("local", func(t *testing.T) { testSnapshotRead(t, false) })
}

func testSnapshotRead(t *testing.T, primary bool) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	peerDB := pgtest.IsolatedPool(t)
	store, other := pgtest.Store(t, db), pgtest.Store(t, peerDB)
	root := t.TempDir()
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	objects := assetstore.NewDirectoryThemeObjects(filepath.Join(root, "private"))
	sc := &svc.ServiceContext{
		DB: db, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Assets: assetstore.Dir{Root: filepath.Join(root, "public")}, ThemeObjects: objects,
		SealingKey: key, StorefrontPublicKey: key.Public(),
		Config: svc.Config{Environment: "development", PreviewOrigin: "https://{token}.preview.test", CatalogEnabled: true,
			ThemeObjects: assetstore.ThemeObjectConfig{Mode: "primary"}},
	}
	if !primary {
		sc.Config.AssetsDir = sc.Assets.Root
		sc.Config.ThemeObjects = assetstore.ThemeObjectConfig{}
		sc.ThemeObjects = nil
		objects = assetstore.NewDirectoryThemeObjects(sc.Config.AssetsDir + ".private")
	}
	sc.Config.ThemeSnapshots = true
	router := newRouter(sc)
	peerSC := *sc
	peerSC.DB = peerDB
	peerRouter := newRouter(&peerSC)
	m := NewModules(sc)
	peerModules := NewModules(&peerSC)
	signIn := func(s uuid.UUID) string {
		m, db := m, db
		if s == other {
			m, db = peerModules, peerDB
		}
		user, session, err := signUpVerified(ctx, m, db, "Snap", uuid.NewString()+"@example.test", "snapshot-fixture-password")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user.ID); err != nil {
			t.Fatal(err)
		}
		return session.Token
	}
	ownerTok, foreignTok := signIn(store), signIn(other)
	th, err := m.Themes.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}

	listed, err := m.Themes.List(ctx, store)
	if err != nil || len(listed) != 1 || listed[0].SnapshotState != "pending" {
		t.Fatalf("installed theme should be awaiting capture: %+v %v", listed, err)
	}

	// Stage a private snapshot object and attach it to theme_snapshots.
	body := []byte("\xff\xd8\xff\xe0snapshot-jpeg-bytes")
	ref := assetstore.NewThemeObjectRef(assetstore.ThemeSnapshot, body)
	var objID uuid.UUID
	if err := db.QueryRow(ctx, `INSERT INTO theme_content_objects(kind,sha256,size,protected_until,verified) VALUES('snapshots',$1,$2,now()+interval '5 minutes',true) RETURNING id`, ref.Hash[:], ref.Size).Scan(&objID); err != nil {
		t.Fatal(err)
	}
	ref.Generation = objID
	if err := objects.Put(ctx, ref, body); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE theme_snapshots SET object_id=$2, content_type='image/jpeg', captured_version=$3, state='ready', captured_at=now() WHERE theme_id=$1`, th.ID, objID, th.Version); err != nil {
		t.Fatal(err)
	}

	get := func(path string, s uuid.UUID, tok, inm string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set(identity.StoreHeader, s.String())
		if inm != "" {
			req.Header.Set("If-None-Match", inm)
		}
		req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: tok})
		rec := httptest.NewRecorder()
		if s == other {
			peerRouter.ServeHTTP(rec, req)
		} else {
			router.ServeHTTP(rec, req)
		}
		return rec
	}

	// List exposes snapshot_url and snapshot_state.
	list := get("/api/v1/themes", store, ownerTok, "")
	if list.Code != 200 || !bytes.Contains(list.Body.Bytes(), []byte(`"snapshot_state":"ready"`)) || !bytes.Contains(list.Body.Bytes(), []byte(`/api/v1/themes/`+th.ID.String()+`/snapshot`)) {
		t.Fatalf("expected snapshot metadata in list: %d %s", list.Code, list.Body.String())
	}

	// Owner reads private snapshot bytes with nosniff + private cache + ETag.
	snap := get("/api/v1/themes/"+th.ID.String()+"/snapshot", store, ownerTok, "")
	if snap.Code != 200 || !bytes.Equal(snap.Body.Bytes(), body) {
		t.Fatalf("owner snapshot read failed: %d", snap.Code)
	}
	if snap.Header().Get("X-Content-Type-Options") != "nosniff" || snap.Header().Get("Content-Type") != "image/jpeg" || !bytes.Contains([]byte(snap.Header().Get("Cache-Control")), []byte("private")) {
		t.Fatalf("unexpected headers: %v", snap.Header())
	}
	etag := snap.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected ETag header")
	}
	if notMod := get("/api/v1/themes/"+th.ID.String()+"/snapshot", store, ownerTok, etag); notMod.Code != http.StatusNotModified {
		t.Fatalf("expected 304 on matching ETag, got %d", notMod.Code)
	}

	// Foreign store must receive 404.
	if foreign := get("/api/v1/themes/"+th.ID.String()+"/snapshot", other, foreignTok, ""); foreign.Code != 404 {
		t.Fatalf("expected 404 for foreign store snapshot read, got %d %s", foreign.Code, foreign.Body.String())
	}
}
