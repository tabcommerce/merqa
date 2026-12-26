package content

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

func TestEditFilePreservesURLAndChecksRevision(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	var id int64
	if err := db.QueryRow(ctx, "INSERT INTO commerce.media_files(name,url) VALUES ('Before','/asset') RETURNING id").Scan(&id); err != nil {
		t.Fatal(err)
	}
	service := New(Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: slog.Default()})})
	actor := audit.Actor{StoreID: store}
	in := FileInput{Name: "After", AltText: "Description"}
	got, err := service.SaveFile(ctx, actor, id, "1", in)
	if err != nil || got.Name != in.Name || got.AltText != in.AltText || got.URL != "/asset" || got.Version != "2" {
		t.Fatalf("saved %+v: %v", got, err)
	}
	if _, err = service.SaveFile(ctx, actor, id, "1", FileInput{Name: "Stale"}); err == nil {
		t.Fatal("stale edit accepted")
	}
}

func TestEditFileCarriesAltTextToRecords(t *testing.T) {
	db := pgtest.Pool(t)
	actor := audit.Actor{StoreID: pgtest.Store(t, db)}
	ctx := t.Context()
	_, err := db.Exec(ctx, `
		INSERT INTO commerce.media_files(id,name,mime_type,url,alt_text) VALUES (42,'Hat','image/png','/hat','Old');
		INSERT INTO commerce.products(id,title,slug,status,product_kind,images) VALUES
		  (10,'Hat','hat','active','variable','[{"id":42,"src":"/hat","alt":"Old","width":800},{"id":9,"alt":"Other"},{"id":42}]');
		INSERT INTO commerce.product_variants(product_id,image) VALUES (10,'{"id":42,"alt":"Custom"}');
		INSERT INTO commerce.product_brands(image) VALUES ('{"id":42,"alt":null}');
		INSERT INTO commerce.collections(mode,image) VALUES ('manual','{"id":"42","alt":"Old"}');
		INSERT INTO commerce.content_entries(kind,status,image) VALUES ('article','publish','{"id":42}');`)
	if err != nil {
		t.Fatal(err)
	}
	service := New(Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: slog.Default()})})
	file, err := service.SaveFile(ctx, actor, 42, "1", FileInput{Name: "Cap", AltText: "Old"})
	if err != nil {
		t.Fatal(err)
	}
	var alt string
	if err := db.QueryRow(ctx, "SELECT image->>'alt' FROM commerce.product_variants WHERE product_id=10").Scan(&alt); err != nil || alt != "Custom" {
		t.Fatalf("rename changed variant alt to %q: %v", alt, err)
	}

	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SET merqa.cdn_purge='on'"); err != nil {
		t.Fatal(err)
	}
	hosted := New(Deps{DB: conn, Audit: service.deps.Audit})
	for _, want := range []string{`Blue "cap"`, ""} {
		file, err = hosted.SaveFile(ctx, actor, 42, file.Version, FileInput{Name: file.Name, AltText: want})
		if err != nil {
			t.Fatal(err)
		}
		var imagesOK, unchanged bool
		var variant, brand, collection, entry string
		err = db.QueryRow(ctx, `
			SELECT p.images = jsonb_build_array(jsonb_build_object('id',42,'src','/hat','alt',$1::text,'width',800),
			         '{"id":9,"alt":"Other"}'::jsonb, jsonb_build_object('id',42,'alt',$1::text)),
			       p.version=1 AND p.updated_at=p.created_at,
			       coalesce(v.image->>'alt','<missing>'), coalesce(b.image->>'alt','<missing>'),
			       coalesce(c.image->>'alt','<missing>'), coalesce(e.image->>'alt','<missing>')
			FROM commerce.products p JOIN commerce.product_variants v ON v.product_id=p.id
			CROSS JOIN commerce.product_brands b CROSS JOIN commerce.collections c CROSS JOIN commerce.content_entries e
			WHERE p.id=10`, want).Scan(&imagesOK, &unchanged, &variant, &brand, &collection, &entry)
		if err != nil || !imagesOK || !unchanged || variant != want || brand != want || collection != want || entry != want {
			t.Fatalf("want alt %q: imagesOK=%v unchanged=%v variant=%q brand=%q collection=%q entry=%q: %v", want, imagesOK, unchanged, variant, brand, collection, entry, err)
		}
	}
	var purges int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.cdn_purge_outbox").Scan(&purges); err != nil || purges != 2 {
		t.Fatalf("want one purge per alt edit, got %d: %v", purges, err)
	}
}

func TestEditFileIncludesConcurrentCoverSelection(t *testing.T) {
	db := pgtest.Pool(t)
	actor := audit.Actor{StoreID: pgtest.Store(t, db)}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := db.Exec(ctx, `INSERT INTO commerce.media_files(id,name,mime_type,url,alt_text) VALUES (42,'Hat','image/png','/hat','Old')`); err != nil {
		t.Fatal(err)
	}
	log := audit.New(audit.Deps{DB: db, Logger: slog.Default()})
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	// Keep the new reference invisible until the file edit has started.
	editor := New(Deps{DB: tx, Audit: log})
	page, err := editor.Save(ctx, actor, "pages", 0, "", "new-page-with-cover", ContentInput{Title: "Hats", Status: "draft", ImageID: 42})
	if err != nil {
		t.Fatal(err)
	}
	files := New(Deps{DB: db, Audit: log})
	done := make(chan error, 1)
	go func() {
		_, err := files.SaveFile(ctx, actor, 42, "1", FileInput{Name: "Hat", AltText: "New"})
		done <- err
	}()
	for {
		select {
		case err := <-done:
			t.Fatalf("file save finished before the new cover was visible: %v", err)
		default:
		}
		var waiting bool
		if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))`,
			int32(tx.Conn().PgConn().PID())).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var got string
	if err := db.QueryRow(ctx, "SELECT image->>'alt' FROM commerce.content_entries WHERE id=$1", page.ID).Scan(&got); err != nil || got != "New" {
		t.Fatalf("cover alt = %q, want New: %v", got, err)
	}
}
