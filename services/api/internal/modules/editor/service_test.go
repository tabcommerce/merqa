package editor

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/settings"
)

func TestEditorContextAndPreviewOverlay(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Pool(t)
	themeService := themes.New(themes.Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}})
	s := New(Deps{DB: pool, Documents: themeService.Documents, PreviewOrigin: "http://{token}.preview.test", Now: time.Now})
	store := pgtest.Store(t, pool)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	peerThemes := themes.New(themes.Deps{DB: peerDB, Assets: assetstore.Dir{Root: t.TempDir()}})
	peer := New(Deps{DB: peerDB, Documents: peerThemes.Documents, PreviewOrigin: "https://{token}.preview.test", Now: time.Now})
	th, err := themeService.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}

	c, err := s.Context(ctx, store, th.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.ContractVersion != themeproto.ContractVersion || len(c.SettingsSchema) == 0 {
		t.Fatalf("contract %d, %d settings groups", c.ContractVersion, len(c.SettingsSchema))
	}
	if hero := c.SectionSchemas["hero"]; hero.Name != "Hero banner" || len(hero.Presets) != 1 || hero.DisabledOn == nil {
		t.Fatalf("hero schema = %+v", hero)
	}
	// The starter's layout mounts header, footer and overlay groups, in that order.
	if got := c.LayoutGroups["theme"]; len(got) != 3 || got[0] != "header-group" || got[2] != "overlay-group" {
		t.Fatalf("layout groups = %v", got)
	}
	for _, d := range c.Documents {
		if !(strings.HasPrefix(d.Path, "templates/") || strings.HasPrefix(d.Path, "sections/") || d.Path == "config/settings_data.json" || d.Path == settings.CheckoutLayoutPath) {
			t.Fatalf("editor received %s", d.Path)
		}
	}
	if _, err := peer.Context(ctx, other, th.ID, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another store read the editor context: %v", err)
	}

	var acquired uuid.UUID
	s.deps.AcquireSample = func(ctx context.Context, storeID, themeID, revisionID, sessionID uuid.UUID) error {
		var owner uuid.UUID
		if err := pool.QueryRow(ctx, `SELECT store_id FROM store_identity WHERE EXISTS(SELECT FROM preview_sessions WHERE id=$1)`, sessionID).Scan(&owner); err != nil || owner != storeID || storeID != store || themeID != th.ID {
			t.Fatalf("committed preview binding: %v", err)
		}
		acquired = sessionID
		return nil
	}
	session, err := s.CreatePreviewSession(ctx, store, th.ID, "editor")
	if err != nil {
		t.Fatal(err)
	}
	if acquired != session.ID {
		t.Fatal("sample not acquired for committed session")
	}
	s.deps.AcquireSample = nil
	token := strings.TrimSuffix(strings.TrimPrefix(session.Origin, "http://"), ".preview.test")
	if len(token) != 32 || strings.ContainsAny(token, ".:/") {
		t.Fatalf("origin = %s", session.Origin)
	}
	files := map[string]string{"templates/index.json": `{"sections":{},"order":[]}`}
	if seq, err := s.UpdateOverlay(ctx, store, session.ID, 2, files); err != nil || seq != 2 {
		t.Fatalf("update: %d %v", seq, err)
	}
	// An older update arriving late is refused.
	if seq, err := s.UpdateOverlay(ctx, store, session.ID, 1, files); !errors.Is(err, ErrStaleSequence) || seq != 2 {
		t.Fatalf("stale update: %d %v", seq, err)
	}
	if _, err := peer.UpdateOverlay(ctx, other, session.ID, 3, files); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another store updated the overlay: %v", err)
	}
	var overlay *OverlayError
	if _, err := s.UpdateOverlay(ctx, store, session.ID, 4, map[string]string{"snippets/x.liquid": "{{ x }}"}); !errors.As(err, &overlay) {
		t.Fatalf("liquid overlay accepted: %v", err)
	}
	link, err := s.CreatePreviewSession(ctx, store, th.ID, "link")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateOverlay(ctx, store, link.ID, 1, files); !errors.As(err, &overlay) {
		t.Fatalf("link session took unsaved documents: %v", err)
	}
}

// The checkout settings (PRD FR-08) are edited and previewed like the
// documents the editor already writes, with the layout contract's checks.
func TestCheckoutLayoutIsEditable(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Pool(t)
	themeService := themes.New(themes.Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}})
	s := New(Deps{DB: pool, Documents: themeService.Documents, PreviewOrigin: "http://{token}.preview.test", Now: time.Now})
	store := pgtest.Store(t, pool)
	th, err := themeService.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Context(ctx, store, th.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range c.Documents {
		if d.Path == settings.CheckoutLayoutPath {
			_, err := settings.ParseCheckoutLayout([]byte(d.Content))
			found = err == nil && len(d.SHA256) == 64
		}
	}
	if !found {
		t.Fatalf("editor context lacks a valid %s", settings.CheckoutLayoutPath)
	}
	session, err := s.CreatePreviewSession(ctx, store, th.ID, "editor")
	if err != nil {
		t.Fatal(err)
	}
	valid := map[string]string{settings.CheckoutLayoutPath: `{"blocks":{"checkout_information":[{"type":"static_content","heading":"Ships today"}]}}`}
	if _, err := s.UpdateOverlay(ctx, store, session.ID, 1, valid); err != nil {
		t.Fatalf("valid checkout layout refused: %v", err)
	}
	var overlay *OverlayError
	invalid := map[string]string{settings.CheckoutLayoutPath: `{"blocks":{"checkout_top":[]}}`}
	if _, err := s.UpdateOverlay(ctx, store, session.ID, 2, invalid); !errors.As(err, &overlay) || len(overlay.Issues) != 1 || overlay.Issues[0].Path != settings.CheckoutLayoutPath {
		t.Fatalf("invalid checkout layout: %v", err)
	}
}

func TestThemePreviewRevisionPin(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Pool(t)
	themeService := themes.New(themes.Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}})
	s := New(Deps{DB: pool, Documents: themeService.Documents, PreviewOrigin: "http://{token}.preview.test", Now: time.Now})
	store := pgtest.Store(t, pool)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	peerThemes := themes.New(themes.Deps{DB: peerDB, Assets: assetstore.Dir{Root: t.TempDir()}})
	peer := New(Deps{DB: peerDB, Documents: peerThemes.Documents, PreviewOrigin: "https://{token}.preview.test", Now: time.Now})
	th, err := themeService.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	history, err := themeService.History(ctx, store, th.ID)
	if err != nil {
		t.Fatal(err)
	}
	link, err := s.CreatePreviewSession(ctx, store, th.ID, "link")
	if err != nil {
		t.Fatal(err)
	}
	if link.RevisionID != history[0].ID {
		t.Fatalf("link not pinned: %+v", link)
	}
	if _, _, err = themeService.Save(ctx, store, th.ID, []themes.Change{{Path: "snippets/after-preview.liquid", Content: []byte("saved after preview")}}); err != nil {
		t.Fatal(err)
	}
	revision, err := s.CreateRevisionPreview(ctx, store, uuid.MustParse(history[0].ID))
	if err != nil {
		t.Fatal(err)
	}
	if revision.RevisionID != link.RevisionID || revision.Kind != "revision" {
		t.Fatalf("historical revision changed: %+v", revision)
	}
	var pinned uuid.UUID
	if err = pool.QueryRow(ctx, "SELECT revision_id FROM preview_sessions WHERE id=$1", link.ID).Scan(&pinned); err != nil || pinned.String() != history[0].ID {
		t.Fatalf("pin changed: %s %v", pinned, err)
	}
	if _, err = peer.CreateRevisionPreview(ctx, other, pinned); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign preview: %v", err)
	}
	if _, err = s.UpdateOverlay(ctx, store, revision.ID, 1, map[string]string{"templates/index.json": `{"sections":{},"order":[]}`}); err == nil {
		t.Fatal("revision preview accepted an overlay")
	}
	if _, err = pool.Exec(ctx, "INSERT INTO store_exit(singleton) VALUES(true)"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateRevisionPreview(ctx, store, pinned); err == nil {
		t.Fatal("exiting store created preview")
	}
}

func previewFixture(t *testing.T) (*Service, uuid.UUID, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	pool := pgtest.Pool(t)
	themeService := themes.New(themes.Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}})
	s := New(Deps{DB: pool, Documents: themeService.Documents, PreviewOrigin: "http://{token}.preview.test", Now: time.Now})
	store := pgtest.Store(t, pool)
	th, err := themeService.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	return s, store, th.ID
}

func TestPreviewQuotaIsPerKind(t *testing.T) {
	s, store, th := previewFixture(t)
	ctx := context.Background()
	for range 100 {
		if _, err := s.CreatePreviewSession(ctx, store, th, "link"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CreatePreviewSession(ctx, store, th, "editor"); err != nil {
		t.Fatalf("100 share links blocked the editor: %v", err)
	}
}

func TestPreviewQuotaEvictsOldestOfKind(t *testing.T) {
	s, store, th := previewFixture(t)
	ctx := context.Background()
	editor, err := s.CreatePreviewSession(ctx, store, th, "editor")
	if err != nil {
		t.Fatal(err)
	}
	var first PreviewSession
	for i := range 100 {
		link, err := s.CreatePreviewSession(ctx, store, th, "link")
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = link
		}
	}
	if _, err := s.CreatePreviewSession(ctx, store, th, "link"); err != nil {
		t.Fatalf("101st link: %v", err)
	}
	var links, firstLeft, editors int
	if err := s.deps.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE kind='link'), count(*) FILTER (WHERE id=$1), count(*) FILTER (WHERE id=$2)
	  FROM preview_sessions WHERE expires_at>now()`, first.ID, editor.ID).Scan(&links, &firstLeft, &editors); err != nil {
		t.Fatal(err)
	}
	if links != 100 || firstLeft != 0 || editors != 1 {
		t.Fatalf("links=%d oldest left=%d editor left=%d", links, firstLeft, editors)
	}
}

func TestOverlayUpdateRenewsEditorSession(t *testing.T) {
	s, store, th := previewFixture(t)
	ctx := context.Background()
	session, err := s.CreatePreviewSession(ctx, store, th, "editor")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"templates/index.json": `{"sections":{},"order":[]}`}
	// 1 h 50 min after creation, 10 minutes before the original expiry.
	if _, err := s.deps.DB.Exec(ctx, `UPDATE preview_sessions SET created_at=now()-interval '110 minutes', expires_at=now()+interval '10 minutes' WHERE id=$1`, session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateOverlay(ctx, store, session.ID, 1, files); err != nil {
		t.Fatal(err)
	}
	// 30 minutes later the original expiry has passed; the session still takes overlays.
	if _, err := s.deps.DB.Exec(ctx, `UPDATE preview_sessions SET created_at=created_at-interval '30 minutes', expires_at=expires_at-interval '30 minutes' WHERE id=$1`, session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateOverlay(ctx, store, session.ID, 2, files); err != nil {
		t.Fatalf("an edited session expired: %v", err)
	}
	// Renewal never passes the absolute cap of 12 hours after creation.
	if _, err := s.deps.DB.Exec(ctx, `UPDATE preview_sessions SET created_at=now()-interval '11 hours', expires_at=now()+interval '5 minutes' WHERE id=$1`, session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateOverlay(ctx, store, session.ID, 3, files); err != nil {
		t.Fatal(err)
	}
	var overCap bool
	if err := s.deps.DB.QueryRow(ctx, `SELECT expires_at > created_at+interval '12 hours' + interval '1 second' FROM preview_sessions WHERE id=$1`, session.ID).Scan(&overCap); err != nil || overCap {
		t.Fatalf("renewed past the cap: %v", err)
	}
}

func TestSupportPreviewDoesNotRenew(t *testing.T) {
	s, store, theme := previewFixture(t)
	limit := time.Now().Add(5 * time.Minute).Truncate(time.Second)
	preview, err := s.CreateSupportPreview(t.Context(), store, theme, limit)
	if err != nil || !preview.ExpiresAt.Equal(limit) {
		t.Fatal(preview.ExpiresAt, err)
	}
	if _, err := s.UpdateOverlay(t.Context(), store, preview.ID, 1, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	var expiry time.Time
	if err := s.deps.DB.QueryRow(t.Context(), "SELECT expires_at FROM preview_sessions WHERE id=$1", preview.ID).Scan(&expiry); err != nil || !expiry.Equal(limit) {
		t.Fatal(expiry, err)
	}
}

func TestFixedSessionURL(t *testing.T) {
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	themeService := themes.New(themes.Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}})
	theme, err := themeService.InstallStarter(t.Context(), store, "")
	if err != nil {
		t.Fatal(err)
	}
	const origin = "https://shop.example:9443"
	service := New(Deps{DB: pool, Documents: themeService.Documents, PreviewOrigin: origin, Now: time.Now})
	for _, kind := range []string{"editor", "link"} {
		s, err := service.CreatePreviewSession(t.Context(), store, theme.ID, kind)
		if err != nil {
			t.Fatal(err)
		}
		token, ok := strings.CutPrefix(s.URL, origin+"/__preview/")
		if s.Origin != origin || !ok || len(token) != 33 || token[32] != '/' {
			t.Errorf("wrong %s URL shape", kind)
		}
	}
}
