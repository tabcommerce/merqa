package content

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/media"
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

func TestSharedMediaReferences(t *testing.T) {
	db := pgtest.Pool(t)
	actor := audit.Actor{StoreID: pgtest.Store(t, db)}
	ctx := t.Context()
	_, err := db.Exec(ctx, `
		INSERT INTO commerce.media_files(id,name,mime_type,url,alt_text,width) VALUES
		  (42,'Hat','image/png','/hat','Old',800),(9,'Other','image/png','/other','Other',400);
		INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES
		  (10,'Hat','hat','active','variable'),(11,'Cap','cap','draft','simple');
		INSERT INTO commerce.product_media(product_id,media_id,position) VALUES (10,42,1),(10,9,2),(11,42,1);
		INSERT INTO commerce.product_variants(product_id,image_id) VALUES (10,42);
		INSERT INTO commerce.product_brands(name,image_id) VALUES ('Store',42);
		INSERT INTO commerce.collections(title,mode,image_id) VALUES ('All','manual',42);
		INSERT INTO commerce.content_entries(title,kind,status,image_id) VALUES ('Story','article','publish',42);`)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SET merqa.cdn_purge='on'"); err != nil {
		t.Fatal(err)
	}
	service := New(Deps{DB: conn, Library: &media.Library{DB: db}, Audit: audit.New(audit.Deps{DB: db, Logger: slog.Default()})})
	version := "1"
	for _, want := range []string{`Blue "cap"`, ""} {
		file, err := service.SaveFile(ctx, actor, 42, version, FileInput{Name: "Cap", AltText: want})
		if err != nil || len(file.References) != 5 {
			t.Fatalf("references %+v: %v", file.References, err)
		}
		version = file.Version
		var ok bool
		err = db.QueryRow(ctx, `SELECT p.version=1 AND p.updated_at=p.created_at
			AND commerce.product_images(10)->0 @> jsonb_build_object('id',42,'src','/hat','alt',$1::text,'width',800)
			AND commerce.product_images(10)->1->>'alt'='Other'
			AND commerce.product_images(11)->0->>'alt'=$1
			AND commerce.media_image(v.image_id)->>'alt'=$1 AND commerce.media_image(b.image_id)->>'alt'=$1
			AND commerce.media_image(c.image_id)->>'alt'=$1 AND commerce.media_image(e.image_id)->>'alt'=$1
			FROM commerce.products p JOIN commerce.product_variants v ON v.product_id=p.id
			CROSS JOIN commerce.product_brands b CROSS JOIN commerce.collections c CROSS JOIN commerce.content_entries e
			WHERE p.id=10`, want).Scan(&ok)
		if err != nil || !ok {
			t.Fatalf("shared alt %q: %v", want, err)
		}
	}
	var purges int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.cdn_purge_outbox").Scan(&purges); err != nil || purges != 2 {
		t.Fatalf("want one purge per alt edit, got %d: %v", purges, err)
	}
	if err := service.DeleteFile(ctx, actor, 42, version); err == nil {
		t.Fatal("deleted referenced file")
	}
	if file, err := service.GetFile(ctx, actor.StoreID, 42); err != nil || file.Version != version || len(file.References) != 5 {
		t.Fatalf("changed linked file: %+v %v", file, err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM commerce.product_media WHERE media_id=42;
 UPDATE commerce.product_brands SET image_id=NULL;
 UPDATE commerce.collections SET image_id=NULL;
 UPDATE commerce.content_entries SET image_id=NULL`); err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteFile(ctx, actor, 42, version); err != nil {
		t.Fatal(err)
	}
	var cleared bool
	err = db.QueryRow(ctx, `SELECT commerce.product_cover_url(10)='/other' AND commerce.product_images(11)='[]'
		AND v.image_id IS NULL AND b.image_id IS NULL AND c.image_id IS NULL AND e.image_id IS NULL
		FROM commerce.product_variants v, commerce.product_brands b, commerce.collections c, commerce.content_entries e`).Scan(&cleared)
	if err != nil || !cleared {
		t.Fatalf("references after file delete: %v", err)
	}
}

func TestEditFileDuringCoverSelection(t *testing.T) {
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
	// A file edit need not wait for an uncommitted cover selection.
	editor := New(Deps{DB: tx, Audit: log})
	page, err := editor.Save(ctx, actor, "pages", 0, "", "new-page-with-cover", ContentInput{Title: "Hats", Status: "draft", ImageID: 42})
	if err != nil {
		t.Fatal(err)
	}
	files := New(Deps{DB: db, Audit: log})
	if _, err := files.SaveFile(ctx, actor, 42, "1", FileInput{Name: "Hat", AltText: "New"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := db.QueryRow(ctx, "SELECT commerce.media_image(image_id)->>'alt' FROM commerce.content_entries WHERE id=$1", page.ID).Scan(&got); err != nil || got != "New" {
		t.Fatalf("cover alt = %q, want New: %v", got, err)
	}
}
