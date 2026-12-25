package content

import (
	"log/slog"
	"maps"
	"testing"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

func TestBlogCountsIncludeDraftArticles(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	var id int64
	err := db.QueryRow(ctx, `
		INSERT INTO commerce.content_entries(kind,title,slug,status)
		VALUES ('blog','News','news','publish') RETURNING id`).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `
		INSERT INTO commerce.content_entries(kind,blog_id,title,slug,status)
		VALUES ('blog',NULL,'Empty','empty','publish'),
		       ('article',$1,'First','first','publish'),
		       ('article',$1,'Next','next','draft')`, id)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{DB: db})
	list, err := svc.List(ctx, store, "blogs", "", "", 1, 5, 0)
	if err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int)
	for _, blog := range list.Items {
		counts[blog.Slug] = blog.Count
	}
	if want := map[string]int{"news": 2, "empty": 0}; !maps.Equal(counts, want) {
		t.Errorf("blog counts = %v, want %v", counts, want)
	}
	blog, err := svc.Get(ctx, store, "blogs", id)
	if err != nil || blog.Count != 2 {
		t.Fatalf("blog count = %d, want 2: %v", blog.Count, err)
	}
}

func TestPendingPageReadAndStoreScope(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	ctx := t.Context()
	var id int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.content_entries(kind,title,slug,status) VALUES ('page','Pending page','pending-page','pending') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{DB: db})
	entry, err := svc.Get(ctx, store, "pages", id)
	if err != nil || entry.Status != "pending" || entry.Title != "Pending page" || entry.Version != "1" {
		t.Fatalf("get: %+v %v", entry, err)
	}
	if _, err = New(Deps{DB: peerDB}).Get(ctx, other, "pages", id); err == nil {
		t.Fatal("cross-store read succeeded")
	}
	list, err := svc.List(ctx, store, "pages", "Pending", "pending", 1, 5, 0)
	if err != nil || list.Total != 1 || len(list.Items) != 1 || list.Items[0] != entry {
		t.Fatalf("list: %+v %v", list, err)
	}
}

func TestNativeEntryCommandsPreserveMetadata(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	s := New(Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: slog.Default()})})
	a := audit.Actor{StoreID: store}
	seo := "Title"
	in := ContentInput{Title: "Page", Content: "<p>Text</p>", Status: "pending", SEOTitle: &seo}
	const key = "create-page-123456"
	page, err := s.Save(ctx, a, "pages", 0, "", key, in)
	if err != nil || page.Version != "1" || page.Status != "pending" || page.Slug != "page" {
		t.Fatalf("created %+v: %v", page, err)
	}
	update := in
	update.SEOTitle = nil
	update.Title = "Updated"
	saved, err := s.Save(ctx, a, "pages", page.ID, page.Version, "", update)
	if err != nil || saved.SEOTitle != seo || saved.Version != "2" {
		t.Fatalf("saved %+v: %v", saved, err)
	}
	replay, err := s.Save(ctx, a, "pages", 0, "", key, in)
	if err != nil || replay != page {
		t.Fatalf("replayed %+v: %v", replay, err)
	}
	if err = s.Delete(ctx, a, "pages", page.ID, "1"); err == nil {
		t.Fatal("stale delete succeeded")
	}
	if err = s.Delete(ctx, a, "pages", page.ID, "2"); err != nil {
		t.Fatal(err)
	}
}
