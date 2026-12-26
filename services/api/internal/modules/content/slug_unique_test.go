package content

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

// A page or a blog owns its URL handle, an article owns it within its blog (content_entries_slug_key).
// A save that would share one is told so; it used to succeed and leave the URL pointing at either entry.
func TestASecondEntryCannotTakeAUsedHandle(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	s := New(Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: slog.Default()})})
	a := audit.Actor{StoreID: store}
	taken := func(err error) bool {
		var e *adminerr.Error
		return errors.As(err, &e) && e.Status == 422 && e.Code == "slug_taken"
	}
	save := func(kind, key string, id int64, version string, in ContentInput) (ContentEntry, error) {
		in.Status = "draft"
		return s.Save(ctx, a, kind, id, version, key, in)
	}

	about, err := save("pages", "slug-page-000001", 0, "", ContentInput{Title: "About"})
	if err != nil || about.Slug != "about" {
		t.Fatalf("first page: %+v %v", about, err)
	}
	if _, err := save("pages", "slug-page-000002", 0, "", ContentInput{Title: "About"}); !taken(err) {
		t.Fatalf("a second page with the handle: %v", err)
	}
	other, err := save("pages", "slug-page-000003", 0, "", ContentInput{Title: "Contact"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := save("pages", "", other.ID, other.Version, ContentInput{Title: "Contact", Slug: "About"}); !taken(err) {
		t.Fatalf("renaming a page onto a used handle: %v", err)
	}
	if got, err := s.Get(ctx, store, "pages", other.ID); err != nil || got.Slug != "contact" || got.Version != other.Version {
		t.Fatalf("the refused rename changed the page: %+v %v", got, err)
	}
	if _, err := save("pages", "", about.ID, about.Version, ContentInput{Title: "About us", Slug: "about"}); err != nil {
		t.Fatalf("a page keeps its own handle across saves: %v", err)
	}

	// A blog may share a page's handle (/blogs/about), and two blogs may each have an article "hello".
	news, err := save("blogs", "slug-blog-000001", 0, "", ContentInput{Title: "News"})
	if err != nil {
		t.Fatal(err)
	}
	journal, err := save("blogs", "slug-blog-000002", 0, "", ContentInput{Title: "Journal", Slug: "about"})
	if err != nil {
		t.Fatalf("a blog with a page's handle: %v", err)
	}
	if _, err := save("blogs", "slug-blog-000003", 0, "", ContentInput{Title: "News"}); !taken(err) {
		t.Fatalf("a second blog with the handle: %v", err)
	}
	if _, err := save("articles", "slug-post-000001", 0, "", ContentInput{Title: "Hello", BlogID: &news.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := save("articles", "slug-post-000002", 0, "", ContentInput{Title: "Hello", BlogID: &journal.ID}); err != nil {
		t.Fatalf("the same handle in another blog: %v", err)
	}
	if _, err := save("articles", "slug-post-000003", 0, "", ContentInput{Title: "Hello", BlogID: &news.ID}); !taken(err) {
		t.Fatalf("a second article of the blog with the handle: %v", err)
	}
}

// An import checks the handle before it writes, in its own snapshot. When an admin save takes the handle
// in between, the row is skipped like any taken handle and the import's transaction stays usable.
func TestImportSkipsAHandleTakenDuringTheWrite(t *testing.T) {
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	ctx := t.Context()
	admin, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Rollback(context.Background()) }()
	if _, err := admin.Exec(ctx, `INSERT INTO commerce.content_entries(kind,title,slug,status) VALUES ('page','Shipping','shipping','publish')`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- pgx.BeginFunc(context.Background(), db, func(tx pgx.Tx) error {
			_, err := ImportEntry(context.Background(), tx, "page", 0, ContentInput{Title: "Shipping policy", Slug: "shipping", Status: "publish"})
			if !errors.Is(err, ErrImportSlugTaken) {
				return errors.Join(errors.New("want ErrImportSlugTaken"), err)
			}
			// The page's other rows still commit.
			_, err = ImportEntry(context.Background(), tx, "page", 0, ContentInput{Title: "Returns", Slug: "returns", Status: "publish"})
			return err
		})
	}()
	deadline := time.Now().Add(10 * time.Second)
	for waiting := false; !waiting; {
		select {
		case err := <-done:
			t.Fatalf("the import did not wait for the open save: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("the import never reached the table")
		}
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity
 WHERE datname = current_database() AND wait_event_type = 'Lock' AND wait_event = 'transactionid')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if err := admin.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var slugs []string
	if err := db.QueryRow(ctx, `SELECT array_agg(slug ORDER BY slug) FROM commerce.content_entries WHERE kind='page'`).Scan(&slugs); err != nil || len(slugs) != 2 || slugs[0] != "returns" || slugs[1] != "shipping" {
		t.Fatalf("pages after the import: %v %v", slugs, err)
	}
}

func TestCollectionHandleAllocation(t *testing.T) {
	db := pgtest.Pool(t)
	a := audit.Actor{StoreID: pgtest.Store(t, db)}
	s := New(Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: slog.Default()})})
	save := func(key, slug string) (ContentEntry, error) {
		return s.Save(t.Context(), a, "collections", 0, "", key, ContentInput{Title: "Summer", Slug: slug})
	}
	for _, want := range []string{"summer", "summer-2", "summer-3", "summer-3"} {
		if entry, err := save("create-collection-"+want, ""); err != nil || entry.Slug != want {
			t.Fatal(entry, err)
		}
	}
	var conflict *adminerr.Error
	if _, err := save("explicit-collection", "summer"); !errors.As(err, &conflict) || conflict.Status != 422 || conflict.Data["field"] != "entry.slug" {
		t.Fatal(err)
	}
}

// A name is all the product editor asks for. A rename must not rewrite
// imported media, and a later reuse of the old name needs its own handle.
func TestCatalogNames(t *testing.T) {
	db := pgtest.Pool(t)
	a := audit.Actor{StoreID: pgtest.Store(t, db)}
	s := New(Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: slog.Default()})})
	ctx := t.Context()
	for _, kind := range []string{"brands", "tags"} {
		t.Run(kind, func(t *testing.T) {
			create := func(name, key string) ContentEntry {
				t.Helper()
				e, err := s.Save(ctx, a, kind, 0, "", kind+"-term-name-"+key, ContentInput{Title: name, Content: "<p>Legacy</p>", Status: "publish"})
				if err != nil {
					t.Fatal(err)
				}
				return e
			}
			old := create("Atlas", "original")
			if kind == "brands" {
				if _, err := db.Exec(ctx, `WITH f AS (INSERT INTO commerce.media_files(url,mime_type) VALUES ('https://example.com/logo.png','image/png') RETURNING id)
UPDATE commerce.product_brands SET image_id=f.id FROM f WHERE product_brands.id=$1`, old.ID); err != nil {
					t.Fatal(err)
				}
				var err error
				old, err = s.Get(ctx, a.StoreID, kind, old.ID)
				if err != nil {
					t.Fatal(err)
				}
			}
			rename := func(e ContentEntry, name string) (ContentEntry, error) {
				return s.Save(ctx, a, kind, e.ID, e.Version, "", ContentInput{Title: name, Content: e.Content, Slug: e.Slug, ImageID: e.ImageID, Status: "publish"})
			}
			next, err := rename(old, "Breeze")
			if err != nil || next.Slug != old.Slug || next.Content != old.Content {
				t.Fatalf("%+v %v", next, err)
			}
			if kind == "brands" && next.ImageURL != "https://example.com/logo.png" {
				t.Error("lost imported brand image")
			}
			another := create("Atlas", "replacement")
			if another.Slug == old.Slug {
				t.Error("reused handle")
			}
			var problem *adminerr.Error
			if _, err = rename(another, "  BREEZE "); !errors.As(err, &problem) || problem.Status != 422 {
				t.Fatalf("accepted duplicate: %v", err)
			}
		})
	}
}
