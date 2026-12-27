package bootstrap

import (
	"os"
	"strings"
	"testing"

	"tabcommerce.io/db-migrator/internal/mediarefs"
)

func TestSharedMediaUpgrade(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 59))
	up(t)
	run(t, db, `
INSERT INTO commerce.media_files(id,mime_type,url,alt_text) VALUES
 (42,'image/png','/new','current'), (43,'image/png','/same.png','Blue'), (44,'image/png','/same.png','Green');
INSERT INTO commerce.products(id,title,slug,status,product_kind,images) VALUES
 (12,'Hat','hat','active','variable','[{"id":"42","src":"/old","alt":"stale"},{"src":"https://example.com/side.png","alt":"Side"},{"id":42}]'),
 (13,'Coat','coat','active','simple','[{"src":"/same.png","alt":"Coat"},{"id":999}]');
INSERT INTO commerce.product_variants(product_id,image) VALUES(12,'{"src":"/red.png","alt":"Red"}');
INSERT INTO commerce.product_brands(image) VALUES('{"url":"https://example.com/side.png","alt":"Side"}');
INSERT INTO commerce.collections(mode,image) VALUES('manual','42');
INSERT INTO commerce.content_entries(kind,status,image) VALUES('page','draft','{"src":"/new"}');`)
	audit, err := os.ReadFile("../../../../db/commerce-audit.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(audit), mediarefs.Source) {
		t.Fatal("audit and migration use different media resolvers")
	}
	review := func(want int) {
		t.Helper()
		var report struct {
			Review struct {
				Unresolved int `json:"unresolved_media"`
			}
		}
		if err := db.QueryRow(t.Context(), string(audit)).Scan(&report); err != nil {
			t.Fatal(err)
		}
		if report.Review.Unresolved != want {
			t.Errorf("unresolved media = %d, want %d", report.Review.Unresolved, want)
		}
	}
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 60))
	review(1)
	if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), "unresolved media") {
		t.Fatalf("expected an unresolved media refusal, got %v", err)
	}
	holds(t, db, "refusal preserves old gallery and leaves the allocator untouched", `
 SELECT version=59 AND NOT dirty AND to_regclass('commerce.product_media') IS NULL
 AND (SELECT images->1->>'id'='999' FROM commerce.products WHERE id=13)
 AND (SELECT last_value=1 AND NOT is_called FROM commerce.media_files_id_seq)
 FROM public.schema_migrations`)
	run(t, db, `UPDATE commerce.products SET images=images-1 WHERE id=13;
 UPDATE commerce.product_brands SET image='{"src":"   "}';
 UPDATE commerce.products SET images='{}' WHERE id=13;
 UPDATE commerce.content_entries SET image='false';
 UPDATE commerce.collections SET image='999';
 UPDATE commerce.product_variants SET image='{"id":"bogus"}'`)
	review(5)
	if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), "unresolved media") {
		t.Fatalf("invalid snapshots must not be discarded: %v", err)
	}
	run(t, db, `UPDATE commerce.products SET images='[{"src":"/same.png","alt":"Coat"}]' WHERE id=13;
 UPDATE commerce.product_brands SET image='{"url":"https://example.com/side.png","alt":"Side"}';
 UPDATE commerce.collections SET image='42';
 UPDATE commerce.product_variants SET image='{"src":"/red.png","alt":"Red"}';
 UPDATE commerce.content_entries SET image='{"src":"/new"}'`)
	review(0)
	facts := commerceAudit(t, db, true)
	check := func() {
		up(t)
		holds(t, db, "ambiguous URL keeps its own description without claiming stored bytes", `
SELECT f.id NOT IN (43,44) AND f.url='/same.png' AND f.storage_key IS NULL AND f.alt_text='Coat'
 AND jsonb_array_length(commerce.product_images(13))=1 AND (SELECT count(*) FROM commerce.media_files)=6
FROM commerce.product_media m JOIN commerce.media_files f ON m.media_id=f.id WHERE m.product_id=13`)
		holds(t, db, "gallery order, imported URLs and variant-only images survive", `
SELECT jsonb_array_length(commerce.product_images(12))=3
 AND commerce.product_images(12)->0 @> '{"id":42,"src":"/new","alt":"current"}'
 AND commerce.product_images(12)->1=commerce.media_image(b.image_id)
 AND commerce.media_image(b.image_id)->>'alt'='Side'
 AND commerce.product_images(12)->2=commerce.media_image(v.image_id)
 AND commerce.media_image(v.image_id)->>'src'='/red.png'
 AND c.image_id=42 AND e.image_id=42
FROM commerce.product_variants v, commerce.product_brands b, commerce.collections c, commerce.content_entries e`)
	}
	check()
	review(0)
	if facts != commerceAudit(t, db, true) {
		t.Fatal("media ownership or order changed during upgrade")
	}
	run(t, db, `SET CONSTRAINTS ALL DEFERRED; UPDATE commerce.product_media SET position=3-position WHERE product_id=12 AND position<=2`)
	if facts == commerceAudit(t, db, true) {
		t.Fatal("audit missed swapped gallery positions")
	}
	run(t, db, `SET CONSTRAINTS ALL DEFERRED; UPDATE commerce.product_media SET position=3-position WHERE product_id=12 AND position<=2`)
	if err := Run([]string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	holds(t, db, "downgrade rebuilds usable images", `SELECT images->0->>'alt'='current' FROM commerce.products WHERE id=12`)
	check()
}
