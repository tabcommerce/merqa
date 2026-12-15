package editor

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestPreviewOverlayReferencesAndSequence(t *testing.T) {
	ctx := context.Background()
	legacy, store, theme := previewFixture(t)
	db := legacy.deps.DB
	peerDB := pgtest.IsolatedPool(t)
	peer := New(Deps{DB: peerDB, PreviewOrigin: "https://{token}.preview.test"})
	other := pgtest.Store(t, peerDB)
	preview, err := legacy.CreatePreviewSession(ctx, store, theme, "editor")
	if err != nil {
		t.Fatal(err)
	}
	session := preview.ID
	objects := assetstore.NewDirectoryThemeObjects(t.TempDir())
	service := New(Deps{DB: db, Documents: legacy.deps.Documents, PreviewOrigin: "https://{token}.preview.test", OverlayObjects: objects})
	files := map[string]string{"config/settings_data.json": `{"current":{}}`}
	if seq, err := legacy.UpdateOverlay(ctx, store, session, 1, files); seq != 1 || err != nil {
		t.Fatalf("legacy overlay: %d, %v", seq, err)
	}
	if seq, err := service.UpdateOverlay(ctx, store, session, 3, files); seq != 3 || err != nil {
		t.Fatalf("private overlay: %d, %v", seq, err)
	}
	if seq, err := service.UpdateOverlay(ctx, store, session, 2, nil); seq != 3 || !errors.Is(err, ErrStaleSequence) {
		t.Fatalf("out of sequence: %d, %v", seq, err)
	}
	if _, err := peer.UpdateOverlay(ctx, other, session, 4, files); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-store overlay: %v", err)
	}
	var sum []byte
	var generation uuid.UUID
	var size int64
	var legacyCleared bool
	if err := db.QueryRow(ctx, `SELECT o.sha256,o.id,o.size,p.overlay='{}'::jsonb FROM preview_sessions p JOIN theme_content_objects o ON o.id=p.overlay_object_id WHERE p.id=$1`, session).Scan(&sum, &generation, &size, &legacyCleared); err != nil || !legacyCleared {
		t.Fatalf("overlay metadata or remaining inline content: %v, cleared=%v", err, legacyCleared)
	}
	body, err := objects.Read(ctx, assetstore.ThemeObjectRef{Kind: assetstore.ThemeFile, Hash: [32]byte(sum), Size: size, Generation: generation})
	if err != nil || string(body) != `{"config/settings_data.json":"{\"current\":{}}"}` {
		t.Fatalf("canonical overlay: %q, %v", body, err)
	}

	if _, err := db.Exec(ctx, `UPDATE theme_write_limits SET objects_used=20000 WHERE true`); err != nil {
		t.Fatal(err)
	}
	var limit *themes.WriteBudgetError
	changed := map[string]string{"config/settings_data.json": `{"current":{"new":true}}`}
	if _, err := service.UpdateOverlay(ctx, store, session, 4, changed); !errors.As(err, &limit) {
		t.Fatalf("new overlay over budget: %v", err)
	}
	if seq, err := service.UpdateOverlay(ctx, store, session, 4, files); err != nil || seq != 4 {
		t.Fatalf("reused overlay: %d, %v", seq, err)
	}

	if _, err := service.UpdateOverlay(ctx, store, session, 5, nil); err != nil {
		t.Fatalf("clear overlay: %v", err)
	}
	var empty bool
	if err := db.QueryRow(ctx, `SELECT overlay_object_id IS NULL AND overlay='{}'::jsonb FROM preview_sessions WHERE id=$1`, session).Scan(&empty); err != nil || !empty {
		t.Fatalf("clear overlay state: %v, %v", empty, err)
	}
	if _, err := db.Exec(ctx, `UPDATE preview_sessions SET expires_at=now() WHERE id=$1`, session); err != nil {
		t.Fatal(err)
	}
	if _, err := service.UpdateOverlay(ctx, store, session, 6, files); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired session: %v", err)
	}
}
