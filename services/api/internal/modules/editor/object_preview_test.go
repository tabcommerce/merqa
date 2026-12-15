package editor

import (
	"context"
	"errors"
	"testing"
	"time"

	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestObjectPreviewGrantScope(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	peerThemes := themes.New(themes.Deps{DB: peerDB, Assets: assetstore.Dir{Root: t.TempDir()}})
	peer := New(Deps{DB: peerDB, Documents: peerThemes.Documents, PreviewOrigin: "https://{token}.preview.test", Now: time.Now})
	ts := themes.New(themes.Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}})
	th, err := ts.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{DB: pool, PreviewOrigin: "https://{token}.preview.test"})
	if _, err := peer.CreateObjectPreview(ctx, other, th.ID, "9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign theme: %v", err)
	}
	for _, kind := range []string{"editor", "link"} {
		if _, err := svc.CreateObjectPreviewKind(ctx, store, th.ID, "9", kind); !errors.Is(err, customdata.ErrUnsupported) {
			t.Fatalf("%s preview: %v", kind, err)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM preview_sessions WHERE theme_id=$1", th.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("unexpected preview grants: %d %v", n, err)
	}
}
