package bootstrap

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// through links the released migrations up to and including version into a new directory.
func through(t *testing.T, dir string, version int) string {
	t.Helper()
	out := t.TempDir()
	names, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		var v int
		for _, c := range filepath.Base(n)[:6] {
			v = v*10 + int(c-'0')
		}
		if v <= version {
			if err := os.Symlink(n, filepath.Join(out, filepath.Base(n))); err != nil {
				t.Fatal(err)
			}
		}
	}
	return out
}

func run(t *testing.T, db *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := db.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func holds(t *testing.T, db *pgxpool.Pool, what, sql string, args ...any) {
	t.Helper()
	var ok bool
	if err := db.QueryRow(t.Context(), sql, args...).Scan(&ok); err != nil || !ok {
		t.Errorf("%s: %t, %v", what, ok, err)
	}
}

const catalog11 = `
INSERT INTO public.store_identity(store_id) VALUES ('11111111-1111-4111-8111-111111111111');
INSERT INTO commerce.products(id,title,slug,status,product_kind,short_description,sku) VALUES
 (1,'Classic Cotton Hoodie','hoodie','active','simple','<p>Soft &amp; warm</p>','HD-100'),
 (2,'Mug','mug','active','variable',NULL,NULL);
INSERT INTO commerce.product_variants(id,product_id,title,sku,status,position) VALUES
 (21,2,'S','MUG-S','publish',1),(22,2,'L','MUG-L','private',2);
INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
SELECT '11111111-1111-4111-8111-111111111111','product',1,'',l,f,v,repeat('a',64),gen_random_uuid() FROM (VALUES
 ('zh_CN','title','经典纯棉连帽卫衣'),('zh_CN','short_description','<p>手感柔软</p>'),('zh_CN','description','<p>正文</p>'),
 ('de_DE','title','Baumwollkapuzenpullover'),('fr_FR','description','<p>Texte</p>'),('fr_FR','short_description','')) x(l,f,v);
`

// Rows release 13 allowed and release 14 does not: entries sharing a URL, documents without an owner.
const store11 = catalog11 + `
INSERT INTO commerce.content_entries(id,kind,blog_id,title,slug,status) VALUES
 (1,'page',NULL,'About','about','publish'),(2,'page',NULL,'About again','about','draft'),(3,'page',NULL,'Third','about','publish'),
 (4,'blog',NULL,'News','news','publish'),(5,'blog',NULL,'Journal','about','publish'),
 (6,'article',4,'Hello','hello','publish'),(7,'article',4,'Hello twice','hello','publish'),(8,'article',5,'Hello elsewhere','hello','publish'),
 (9,'page',NULL,'Untitled',NULL,'draft'),(10,'page',NULL,'Untitled too',NULL,'draft'),(11,'page',NULL,'Blank','','draft'),(12,'page',NULL,'Blank too','','draft');
INSERT INTO commerce.native_metafield_documents(id,source_id,owner_type,owner_id,values_json) VALUES
 (1,'11111111-1111-4111-8111-111111111111','product',1,'{"custom":{"material":"cotton"}}'),
 (2,'11111111-1111-4111-8111-111111111111','product',99,'{"custom":{"material":"gone"}}'),
 (3,'11111111-1111-4111-8111-111111111111','variant',21,'{"custom":{"size":"s"}}'),
 (4,'11111111-1111-4111-8111-111111111111','variant',98,'{"custom":{"size":"gone"}}'),
 (5,'11111111-1111-4111-8111-111111111111','shop',0,'{"custom":{"motto":"kept"}}'),
 (6,'11111111-1111-4111-8111-111111111111','customer',97,'{"custom":{"vip":"true"}}');
INSERT INTO commerce.custom_data_commands(operation,idempotency_key,request_digest,result_id,result_revision,result_json,expires_at) VALUES
 ('metafields.patch','live-orphan',decode(repeat('ab',32),'hex'),2,1,'{"id":2}',now()+interval '1 day'),
 ('metafields.patch','old-orphan',decode(repeat('ab',32),'hex'),4,1,'{"id":4}',now()-interval '1 day'),
 ('metafields.patch','live-kept',decode(repeat('ab',32),'hex'),1,1,'{"id":1}',now()+interval '1 day');
INSERT INTO commerce.customers(id,email) VALUES (1,'ada@example.test'),(2,NULL),(3,NULL),(4,''),(5,'');
`

// A store that ran release 13 keeps its data through 000014: the search projection is rebuilt from the
// masters, entries that shared a URL get distinct ones, and metafield documents without an owner go.
func TestUpgradeTo12RebuildsSearchAndSettlesExistingRows(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 13))
	up(t)
	run(t, db, store11)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 14))
	up(t)

	holds(t, db, "the store's own text and SKUs are projected", `SELECT count(*) = 2 AND bool_and(
 CASE product_id WHEN 1 THEN (title_lower, summary_lower, sku_lower) = ('classic cotton hoodie', 'soft & warm', 'hd-100')
 ELSE title_lower = 'mug' AND coalesce(summary_lower, '') = '' AND sku_lower = 'mug-s' END)
 FROM commerce.translation_search_texts WHERE (market_id, locale) = ('', '')`)
	holds(t, db, "translations are projected per language, without body text or empty rows", `SELECT count(*) = 2
 AND bool_or(locale = 'zh_CN' AND title_lower = '经典纯棉连帽卫衣' AND summary_lower = '手感柔软' AND sku_lower IS NULL)
 AND bool_or(locale = 'de_DE' AND title_lower = 'baumwollkapuzenpullover' AND summary_lower IS NULL)
 FROM commerce.translation_search_texts WHERE locale <> ''`)

	holds(t, db, "the oldest entry keeps a shared URL, the others get their id", `SELECT
 array_agg(slug ORDER BY id) FILTER (WHERE id <= 8) = ARRAY['about','about-2','about-3','news','about','hello','hello-7','hello']
 AND count(*) FILTER (WHERE id > 8 AND coalesce(slug, '') = '') = 4
 AND bool_and(version = CASE WHEN id IN (2, 3, 7) THEN 2 ELSE 1 END) FROM commerce.content_entries`)
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.content_entries(id,kind,title,slug,status) VALUES (101,'page','Clash','about','draft')`); err == nil || !strings.Contains(err.Error(), "content_entries_slug_key") {
		t.Errorf("a second page took a used slug: %v", err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.content_entries(id,kind,blog_id,title,slug,status) VALUES (102,'article',5,'Clash','hello','draft')`); err == nil || !strings.Contains(err.Error(), "content_entries_slug_key") {
		t.Errorf("a second article of one blog took a used slug: %v", err)
	}
	run(t, db, `INSERT INTO commerce.content_entries(id,kind,blog_id,title,slug,status) VALUES (103,'article',4,'Free','about','draft')`)

	holds(t, db, "documents of deleted products and variants are gone, every other one stays",
		`SELECT array_agg(id ORDER BY id) = ARRAY[1,3,5,6]::bigint[] FROM commerce.native_metafield_documents`)
	holds(t, db, "a removed document's receipts no longer replay it", `SELECT count(*) = 2
 AND bool_or(idempotency_key = 'live-orphan' AND result_id = 0 AND result_json IS NULL)
 AND bool_or(idempotency_key = 'live-kept' AND result_id = 1) FROM commerce.custom_data_commands`)

	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.customers(id,email) VALUES (101,'ADA@Example.test')`); err == nil || !strings.Contains(err.Error(), "customers_email_key") {
		t.Errorf("a second customer took a used address: %v", err)
	}
	run(t, db, `INSERT INTO commerce.customers(id,email) VALUES (102,NULL), (103,'')`)
}

// Two customers sharing an address is the merchant's to settle: the migration names them and changes nothing.
func TestUpgradeTo12StopsOnCustomersSharingAnAddress(t *testing.T) {
	db, dir, dsn := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 13))
	up(t)
	run(t, db, store11)
	run(t, db, `INSERT INTO commerce.customers(id,email) VALUES (7,'Ada@Example.TEST'),(8,'bob@example.test')`)
	before := schemaDump(t, dsn)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 14))
	err := Run([]string{"up"})
	if err == nil || !strings.Contains(err.Error(), "customers share an email address: ada@example.test (customer ids 1, 7)") {
		t.Fatalf("migration over duplicate addresses: %v", err)
	}
	holds(t, db, "the store stays on release 13", `SELECT version = 13 AND NOT dirty FROM public.schema_migrations`)
	if !bytes.Equal(before, schemaDump(t, dsn)) {
		t.Fatal("the refused migration changed the schema")
	}
	holds(t, db, "the refused migration changed no row", `SELECT (SELECT count(*) FROM commerce.content_entries WHERE slug = 'about') = 4
 AND (SELECT count(*) FROM commerce.native_metafield_documents) = 6`)
	run(t, db, `DELETE FROM commerce.customers WHERE id = 7`)
	up(t)
	holds(t, db, "the settled store upgrades", `SELECT version = 14 AND NOT dirty FROM public.schema_migrations`)
}

// Rolling 000014 back returns release 13's schema, with its projection rebuilt and maintained again.
func TestDowngradeFrom12RestoresRelease11(t *testing.T) {
	old, dir, oldDSN := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 13))
	up(t)
	want := schemaDump(t, oldDSN)
	old.Close()

	db, dir, dsn := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 14))
	up(t)
	run(t, db, catalog11)
	if err := Run([]string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	if got := schemaDump(t, dsn); !bytes.Equal(want, got) {
		t.Fatalf("schema after down differs from release 13 (%d and %d bytes)", len(want), len(got))
	}
	holds(t, db, "release 13's projection is rebuilt", `SELECT count(*) = 3
 AND bool_or(locale = 'zh_CN' AND title = '经典纯棉连帽卫衣' AND short_description = '手感柔软' AND description = '正文')
 FROM commerce.translation_search_texts`)
	run(t, db, `UPDATE commerce.translation_fields SET value = 'Kapuzenpullover' WHERE locale = 'de_DE' AND field = 'title'`)
	holds(t, db, "release 13's trigger maintains it", `SELECT title = 'Kapuzenpullover' FROM commerce.translation_search_texts WHERE locale = 'de_DE'`)
}
