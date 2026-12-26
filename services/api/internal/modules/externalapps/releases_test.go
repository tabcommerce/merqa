package externalapps

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/domain/placements"
	"tabcommerce.io/platform/externalapp"
)

func TestAppReleaseLifecycle(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	pub, _, _ := ed25519.GenerateKey(nil)
	raw := strings.Replace(body(clientID), `"manifest_version":1`, fmt.Sprintf(`"manifest_version":1,"registry":{"url":"https://registry.example.org/app.json","public_key":"%s"}`, base64.RawURLEncoding.EncodeToString(pub)), 1)
	doc, err := externalapp.ParseManifest(clientID, []byte(raw), []string{"orders.read"}, false)
	if err != nil {
		t.Fatal(err)
	}
	f.fetch.cache[clientID].doc = doc
	d := f.decision(t)
	if d.TrustDigest == "" {
		t.Fatal("missing publisher acknowledgement")
	}
	d.TrustDigest = ""
	if _, err = f.Decide(ctx, f.owner, d); !errors.Is(err, ErrChanged) {
		t.Fatalf("silent source approval: %v", err)
	}
	p := f.issue(t, f.grant(t))
	id := p.InstallationID
	seq := int64(1)
	fetch := func(ctx context.Context, source externalapp.Registry, client string, dev bool) (externalapp.Release, error) {
		if source != *doc.Merqa.Registry || client != clientID {
			t.Fatal("unapproved source")
		}
		return externalapp.Release{ClientID: clientID, Sequence: seq, Version: fmt.Sprint(seq), AssetURL: fmt.Sprintf("https://cdn.example.org/%d/", seq), Files: map[string]string{"blocks/demo.liquid": "{{ product.title }}"}}, nil
	}
	sync := func(wantErr bool) {
		t.Helper()
		if err := f.syncRelease(ctx, id, fetch); (err != nil) != wantErr {
			t.Fatalf("seq %d: %v", seq, err)
		}
	}
	sync(false)
	sync(false)
	seq = 2
	sync(false)
	seq = 1
	sync(true)
	f.check(t, `SELECT active->>'version'='2' AND previous->>'version'='1' AND generation=2 FROM external_app_releases`)
	if _, err := f.ChangeRelease(ctx, uuid.New(), id, 1, 2, "rollback", "r1"); !errors.Is(err, ErrOwner) {
		t.Fatal(err)
	}
	if _, err := f.ChangeRelease(ctx, f.owner, id, 1, 1, "rollback", "r1"); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	s, err := f.ChangeRelease(ctx, f.owner, id, 1, 2, "rollback", "r1")
	if err != nil || s.Version != "1" || !s.Paused {
		t.Fatalf("%+v %v", s, err)
	}
	if replay, err := f.ChangeRelease(ctx, f.owner, id, 1, 2, "rollback", "r1"); err != nil || replay != s {
		t.Fatalf("rollback replay %+v %v", replay, err)
	}
	if _, err := f.ChangeRelease(ctx, f.owner, id, 1, 3, "resume", "r1"); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed replay %v", err)
	}
	seq = 3
	sync(false)
	f.check(t, `SELECT release->>'version'='1' FROM active_app_extensions`)
	if _, err = f.ChangeRelease(ctx, f.owner, id, 1, 3, "resume", "r2"); err != nil {
		t.Fatal(err)
	}
	sync(false)
	f.check(t, `SELECT release->>'version'='3' FROM active_app_extensions`)
	seq = 4
	err = f.syncRelease(ctx, id, func(ctx context.Context, src externalapp.Registry, client string, dev bool) (externalapp.Release, error) {
		if _, e := f.Uninstall(ctx, f.owner, id, 1, "retain"); e != nil {
			t.Fatal(e)
		}
		return fetch(ctx, src, client, dev)
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked in flight: %v", err)
	}
	f.check(t, `SELECT NOT EXISTS(SELECT FROM active_app_extensions)`)
	sync(true)
}

func TestOfflineWorkspace(t *testing.T) {
	f := setup(t)
	p := f.issue(t, f.grant(t))
	if _, err := f.Workspace(t.Context(), uuid.New(), p.StoreID); !errors.Is(err, ErrOwner) {
		t.Fatal(err)
	}
	got, err := f.Workspace(t.Context(), f.owner, p.StoreID)
	if err != nil || len(got.Installed) != 1 || got.Installed[0].ID != p.InstallationID || len(got.Connections) != 2 || got.Connections[0].Name != "Klaviyo" || got.Connections[1].Name != "Shippo" {
		t.Fatalf("workspace: %+v %v", got, err)
	}
}

// Use a real signed package, the OAuth code path and a real placement. The
// publisher and local development directory can disappear after activation.
func TestSignedReleaseOfflineRender(t *testing.T) {
	f := setup(t)
	f.fetch.development = true
	ctx := t.Context()
	dir := t.TempDir()
	t.Setenv("MERQA_EXTENSION_DEV_DIR", dir)
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	metadata := strings.Replace(body(clientID), `"manifest_version":1`, fmt.Sprintf(`"manifest_version":1,"registry":{"url":"https://registry.example.org/latest.json","public_key":"%s"}`, base64.RawURLEncoding.EncodeToString(pub)), 1)
	doc, err := externalapp.ParseManifest(clientID, []byte(metadata), []string{"orders.read"}, true)
	if err != nil {
		t.Fatal(err)
	}
	f.fetch.cache[clientID].doc = doc
	release := externalapp.Release{ClientID: clientID, Sequence: 1, Version: "v1", AssetURL: "https://cdn.example.org/v1/", Files: map[string]string{"blocks/widget.liquid": "{% render 'welcome' %}", "snippets/welcome.liquid": "{{ shop.name }}"}}
	pack, err := externalapp.SignRelease(release, key, true)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(clientID))))
	if err = os.WriteFile(path, pack, 0600); err != nil {
		t.Fatal(err)
	}
	p := f.issue(t, f.grant(t))
	select {
	case id := <-f.releaseWake:
		if id != p.InstallationID {
			t.Fatal(id)
		}
	default:
		t.Fatal("OAuth commit did not request an update")
	}
	if err = f.syncRelease(ctx, p.InstallationID, externalapp.FetchRelease); err != nil {
		t.Fatal(err)
	}
	theme := uuid.New()
	f.exec(t, `UPDATE themes SET role='unpublished' WHERE role='main'`)
	f.exec(t, `INSERT INTO themes(id,name,role) VALUES($1,'Demo','main')`, theme)
	svc := placements.New(f.db, true).WithThemeChange(themes.RecordAppSettings)
	draft := []placements.AppPlacement{{ID: "widget", Target: "theme.embed", Path: "blocks/widget.liquid", Position: "body_end", InstallationID: p.InstallationID}}
	if _, err = svc.Update(ctx, f.owner, theme.String(), placements.PlacementCommand{Action: "save", IdempotencyKey: "save", Draft: draft}); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Update(ctx, f.owner, theme.String(), placements.PlacementCommand{Action: "publish", IdempotencyKey: "publish", ExpectedRevision: 1}); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = f.syncRelease(ctx, p.InstallationID, externalapp.FetchRelease); err == nil {
		t.Fatal("expected unavailable registry")
	}
	var count int
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM theme_revisions r JOIN theme_revision_placements p ON p.revision_id=r.id WHERE r.theme_id=$1 AND p.settings->0->>'id'='widget'`, theme).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected one saved theme revision with widget: %d %v", count, err)
	}
	got, err := svc.Theme(ctx, theme, "product")
	if err != nil || got == nil || len(got.Placements) != 1 || got.Packages[p.InstallationID.String()].Files["snippets/welcome.liquid"] != "{{ shop.name }}" {
		t.Fatalf("offline package: %+v %v", got, err)
	}
	// A reauthorization that drops publisher trust also removes the local cache.
	legacy, err := externalapp.ParseManifest(clientID, []byte(body(clientID)), []string{"orders.read"}, true)
	if err != nil {
		t.Fatal(err)
	}
	f.fetch.cache[clientID].doc = legacy
	f.issue(t, f.grant(t))
	if got, err = svc.Theme(ctx, theme, "product"); err != nil || got != nil {
		t.Fatalf("stale publisher: %+v %v", got, err)
	}
}
