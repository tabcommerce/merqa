package content

import (
	"log/slog"
	"testing"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

func TestNativeMenuReadsFilterByStoreAndPage(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	ctx := t.Context()
	var id int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.menus(title,handle,items) VALUES ('Main','main','[{"key":"home","kind":"custom","url":"/","title":"Home"}]') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{DB: db})
	m, err := s.GetMenu(ctx, store, id)
	if err != nil || m.Slug != "main" || m.Version != "1" || len(m.Items) != 1 || m.Items[0].Key != "home" {
		t.Fatalf("menu %+v: %v", m, err)
	}
	if _, err := New(Deps{DB: peerDB}).GetMenu(ctx, other, id); err == nil {
		t.Fatal("cross-store read succeeded")
	}
	list, err := s.ListMenus(ctx, store, "ain", 2, 1)
	if err != nil || list.Total != 1 || list.Pages != 1 || len(list.Items) != 0 {
		t.Fatalf("page %+v: %v", list, err)
	}
}

func TestNativeMenuCommandsReplayAndRejectStaleEdits(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	s := New(Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: slog.Default()})})
	a := audit.Actor{StoreID: store}
	key := "create-menu-123456"
	in := MenuInput{Title: "Main", Items: []MenuItem{{Key: "home", Title: "Home", Kind: "custom", URL: "/"}}}
	saved, err := s.SaveMenu(ctx, a, 0, "", key, in)
	if err != nil || saved.Version != "1" || len(saved.Items) != 1 || saved.Items[0].ID == 0 {
		t.Fatalf("created %+v: %v", saved, err)
	}
	update := saved.MenuInput
	update.Title = "Updated"
	changed, err := s.SaveMenu(ctx, a, saved.ID, saved.Version, "", update)
	if err != nil || changed.Version != "2" {
		t.Fatalf("updated %+v: %v", changed, err)
	}
	replay, err := s.SaveMenu(ctx, a, 0, "", key, in)
	if err != nil || replay.ID != saved.ID || replay.Title != "Main" || replay.Version != "1" {
		t.Fatalf("replayed %+v: %v", replay, err)
	}
	if _, err = s.SaveMenu(ctx, a, 0, "", key, update); err == nil {
		t.Fatal("key reused for another intent")
	}
	if err = s.DeleteMenu(ctx, a, saved.ID, "1"); err == nil {
		t.Fatal("stale delete succeeded")
	}
	if err = s.DeleteMenu(ctx, a, saved.ID, "2"); err != nil {
		t.Fatal(err)
	}
}
