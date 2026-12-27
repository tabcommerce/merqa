package storeexit

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/domain/support"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func TestNativeCommerceRoundTrip(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx := t.Context()
	store, other := pgtest.Store(t, db), pgtest.Store(t, db)
	{
		if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind,regular_price) SELECT n, 'Résumé', n::text, 'active', CASE WHEN n=1256 THEN 'variable' ELSE 'simple' END, 19.123456 FROM generate_series(1000,1256) n`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO commerce.media_files(id,url,alt_text,mime_type) VALUES(20,'/hat','Black','image/png');
			INSERT INTO commerce.product_media VALUES(1256,20,1)`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `WITH o AS (INSERT INTO commerce.product_options(product_id,name,position) VALUES(1256,'Size',1) RETURNING id),
 x AS (INSERT INTO commerce.product_option_values(id,option_id,name,position) SELECT 4100,id,'L',1 FROM o RETURNING id,option_id),
 v AS (INSERT INTO commerce.product_variants(id,product_id,sku,status,image_id,metadata) VALUES (9,1256,'last','private',20,'{"size":"L"}') RETURNING id)
 INSERT INTO commerce.variant_option_values SELECT v.id,x.option_id,x.id FROM v,x`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.withdrawal_receipts(request_key,intent,statement,locale,market,matched,customer_event,merchant_event) VALUES('withdrawal','digest','{"email":"buyer@example.test"}','fr','fr',false,gen_random_uuid(),gen_random_uuid())`); err != nil {
		t.Fatal(err)
	}
	export := func() []byte {
		t.Helper()
		var out bytes.Buffer
		n, err := writeNativeCommerce(ctx, sqlc.New(db), store, time.Time{}, &out)
		if err != nil || n != 264 {
			t.Fatalf("exported %d rows: %v", n, err)
		}
		return out.Bytes()
	}
	data := export()
	restore := func(id uuid.UUID) error {
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			return restoreNativeCommerce(ctx, exitrestore.New(tx), id, time.Time{}, bytes.NewReader(data), 264)
		})
	}
	if err := restore(other); err == nil {
		t.Fatal("accepted rows belonging to another store")
	}
	if _, err := db.Exec(ctx, `DELETE FROM commerce.products; DELETE FROM commerce.media_files`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "DELETE FROM commerce.withdrawal_receipts"); err != nil {
		t.Fatal(err)
	}
	if err := restore(store); err != nil {
		t.Fatal(err)
	}
	var preserved bool
	if err := db.QueryRow(ctx, `SELECT commerce.variant_selected_options(9)='[{"name":"Size","value":"L"}]' AND status='private' AND commerce.media_image(image_id)->>'alt'='Black' AND metadata='{"size":"L"}'::jsonb FROM commerce.product_variants WHERE id=9`).Scan(&preserved); err != nil || !preserved {
		t.Fatalf("restored variant lost status or metadata: %v", err)
	}
	if !bytes.Equal(data, export()) {
		t.Fatal("native product and variant facts changed after restore")
	}
	var next int64
	if err := db.QueryRow(ctx, `SELECT nextval('commerce.product_option_values_id_seq')`).Scan(&next); err != nil || next <= 4100 {
		t.Fatalf("next option value id %d: %v", next, err)
	}
	if err := db.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,status,product_kind) VALUES ('New', 'new', 'draft', 'simple') RETURNING id`).Scan(&next); err != nil || next <= 1256 {
		t.Fatalf("next product id %d: %v", next, err)
	}
}

func TestRestorePreservesSharedProductAndVariantSequence(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES (10, 'Test', 'test', 'active', 'variable')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.product_variants(id,product_id) VALUES (11, 10)`); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	count, err := writeNativeCommerce(ctx, sqlc.New(db), store, time.Time{}, &archive)
	if err != nil || count != 2 {
		t.Fatalf("exported %d rows: %v", count, err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM commerce.products`); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return restoreNativeCommerce(ctx, exitrestore.New(tx), store, time.Time{}, &archive, count)
	}); err != nil {
		t.Fatal(err)
	}
	var next int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,status,product_kind) VALUES ('Next', 'next', 'draft', 'simple') RETURNING id`).Scan(&next); err != nil || next != 12 {
		t.Fatalf("next product ID = %d, want 12: %v", next, err)
	}
}

// A store's collections and its source category mapping leave and return together
// (packages/contracts/catalog-collections.md §2.1): after a restore every source
// category still names the same collection, with the same members and old path.
func TestCollectionsAndCategoryMappingRoundTrip(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx := t.Context()
	store, other, source := pgtest.Store(t, db), pgtest.Store(t, db), uuid.New()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	{
		exec(`INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES (1, 'Desk', 'desk', 'active', 'simple'), (2, 'Stool', 'stool', 'active', 'simple')`)
		exec(`INSERT INTO commerce.collections(id,title,slug,mode,storefront_visible,sort_order,sources) VALUES (10, 'Furniture', 'furniture', 'manual', true, 'title_asc', '[{"product_ids":[1,2],"excluded_product_ids":[]}]'), (11, 'Chairs', 'chairs', 'manual', true, 'title_asc', '[{"product_ids":[2],"excluded_product_ids":[]}]'), (12, 'Chairs', 'chairs-2', 'manual', false, 'title_asc', '[{"product_ids":[],"excluded_product_ids":[]}]')`)
		exec(`INSERT INTO commerce.collection_products(collection_id,product_id,position,manual) VALUES (10, 1, 1, true), (10, 2, 2, true), (11, 2, 1, true)`)
		exec(`INSERT INTO commerce.conversion_receipts(source_id,category_id,collection_id,original_path) VALUES ($1, 5, 10, '/product-category/furniture/'), ($1, 6, 11, '/product-category/furniture/chairs/'), ($1, 7, 12, '/product-category/furniture/chairs/chairs/')`, source)
	}
	const facts = `SELECT coalesce(jsonb_agg(jsonb_build_array(r.category_id,r.collection_id,r.original_path,c.title,c.slug,c.storefront_visible,c.sources,
		(SELECT coalesce(jsonb_agg(l.product_id ORDER BY l.position),'[]') FROM commerce.collection_products l WHERE l.collection_id=c.id)) ORDER BY r.category_id),'[]')::text
		FROM commerce.conversion_receipts r JOIN commerce.collections c ON c.id=r.collection_id WHERE r.source_id=$1`
	read := func(id uuid.UUID) string {
		t.Helper()
		var out string
		if err := db.QueryRow(ctx, facts, source).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before, untouched := read(store), read(other)
	var commerce, receipts bytes.Buffer
	rows, err := writeNativeCommerce(ctx, sqlc.New(db), store, time.Time{}, &commerce)
	if err != nil || rows != 8 {
		t.Fatalf("exported %d commerce rows: %v", rows, err)
	}
	mapped, err := writeConversions(ctx, sqlc.New(db), store, time.Time{}, &receipts)
	if err != nil || mapped != 3 {
		t.Fatalf("exported %d receipts: %v", mapped, err)
	}
	if bytes.Contains(commerce.Bytes(), []byte("product_categor")) {
		t.Fatal("the bundle still carries a product category section")
	}
	exec(`DELETE FROM commerce.conversion_receipts`)
	exec(`DELETE FROM commerce.collections`)
	exec(`DELETE FROM commerce.products`)
	if got := read(store); got != "[]" {
		t.Fatalf("fixture not cleared: %s", got)
	}
	if err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := exitrestore.New(tx)
		if err := restoreNativeCommerce(ctx, q, store, time.Time{}, bytes.NewReader(commerce.Bytes()), rows); err != nil {
			return err
		}
		return restoreConversions(ctx, q, store, time.Time{}, bytes.NewReader(receipts.Bytes()), mapped)
	}); err != nil {
		t.Fatal(err)
	}
	if got := read(store); got != before {
		t.Fatalf("mapping after restore:\n%s\nwant:\n%s", got, before)
	}
	if got := read(other); got != untouched {
		t.Fatalf("another store changed:\n%s", got)
	}
	// A bundle of another store restores nothing here.
	if err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return restoreConversions(ctx, exitrestore.New(tx), other, time.Time{}, bytes.NewReader(receipts.Bytes()), mapped)
	}); err == nil {
		t.Fatal("accepted another store's mapping")
	}
	// A section of the removed category tables is refused, not skipped.
	old := bytes.Replace(commerce.Bytes(), []byte(`"section":"collection_products"`), []byte(`"section":"product_category_links"`), 1)
	if bytes.Equal(old, commerce.Bytes()) {
		t.Fatal("fixture: no collection_products row to rewrite")
	}
	exec(`DELETE FROM commerce.conversion_receipts`)
	exec(`DELETE FROM commerce.collections`)
	exec(`DELETE FROM commerce.products`)
	if err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return restoreNativeCommerce(ctx, exitrestore.New(tx), store, time.Time{}, bytes.NewReader(old), rows)
	}); err == nil {
		t.Fatal("restored a bundle with a product category section")
	}
}

// An archive row written while stock_status could be missing, or could hold an import source's
// own word, restores as in stock, which is how every reader showed it; a known status is kept.
func TestRestoreSettlesAMissingStockStatus(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx := t.Context()
	pgtest.Store(t, db)
	entries := `[
		{"section":"products","fact":{"id":20,"title":"Old","slug":"old","status":"active","product_kind":"variable","version":1,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}},
		{"section":"products","fact":{"id":21,"title":"Out","slug":"out","status":"active","product_kind":"simple","stock_status":"outofstock","version":1,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}},
		{"section":"product_variants","fact":{"id":22,"product_id":20,"stock_status":"preorder","version":1,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}},
		{"section":"product_variants","fact":{"id":23,"product_id":20,"stock_status":"onbackorder","version":1,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}},
		{"section":"product_variants","fact":{"id":24,"product_id":20,"version":1,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}}]`
	if _, err := exitrestore.New(db).RestoreExitNativeCommerce(ctx, []byte(entries)); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := db.QueryRow(ctx, `SELECT string_agg(id||'='||stock_status, ' ' ORDER BY id) FROM (
		SELECT id,stock_status FROM commerce.products UNION ALL SELECT id,stock_status FROM commerce.product_variants) rows`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "20=instock 21=outofstock 22=instock 23=onbackorder 24=instock"; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestSupportRestoreTarget(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx := t.Context()
	tables, err := targetTables(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"", "UPDATE commerce.support_duty SET paused=true", "UPDATE commerce.support_capacity SET retention_days=30", "DELETE FROM commerce.support_capacity"} {
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if change != "" {
			if _, err := tx.Exec(ctx, change); err != nil {
				t.Fatal(err)
			}
		}
		err = lockEmptyTarget(ctx, tx, tables, uuid.New())
		if e := tx.Rollback(ctx); e != nil {
			t.Fatal(e)
		}
		if change == "" && err != nil || change != "" && err != ErrNonempty {
			t.Fatalf("change %q: %v", change, err)
		}
	}
}

func supportDisk(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"MERQA_SUPPORT_STORAGE", "MERQA_MANAGED_MEDIA", "THEME_OBJECT_MODE", "SUPPORT_S3_ENDPOINT", "SUPPORT_S3_REGION", "SUPPORT_S3_BUCKET", "SUPPORT_S3_ACCESS_KEY_ID", "SUPPORT_S3_SECRET_ACCESS_KEY"} {
		t.Setenv(name, "")
	}
	assets := filepath.Join(t.TempDir(), "assets")
	t.Setenv("ASSETS_DIR", assets)
	return assets
}

func TestManagedPrivateDiskSupportArchive(t *testing.T) {
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	store := pgtest.Store(t, db)
	assets := supportDisk(t)
	t.Setenv("MERQA_MANAGED_MEDIA", "1")
	t.Setenv("MERQA_SUPPORT_STORAGE", "private-disk")
	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	visitor := uuid.NewString()
	inbox := support.New(db, assets)
	thread, err := inbox.Send(ctx, visitor, support.Command{IdempotencyKey: "receipt", Name: "receipt.png", Data: photo.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	id := thread.Messages[0].File.ID
	file, err := inbox.Download(ctx, visitor, id)
	if err != nil || !bytes.Equal(file.Data, photo.Bytes()) {
		t.Fatalf("download: %v", err)
	}
	var items []MediaFile
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var err error
		items, err = mediaInventory(ctx, tx, store, time.Now().UTC())
		return err
	}); err != nil || len(items) != 1 || items[0].ArchivePath() != "private/support/"+store.String()+"/"+id.String() {
		t.Fatalf("inventory: %v %v", items, err)
	}
	lib := Library{}
	var exported bytes.Buffer
	if err := lib.CopyVerified(ctx, store, items[0], &exported); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "assets")
	// Web and worker configuration trims ASSETS_DIR before opening storage.
	t.Setenv("ASSETS_DIR", target+" ")
	if err := lib.Install(ctx, store, items[0], exported.Bytes()); err != nil {
		t.Fatal(err)
	}
	restored := support.New(db, target)
	file, err = restored.File(ctx, thread.Conversation.ID, id)
	if err != nil || !bytes.Equal(file.Data, photo.Bytes()) {
		t.Fatalf("restored attachment: %v", err)
	}
	path := filepath.Join(target+".private", "support", store.String(), id.String())
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, photo.Bytes()) {
		t.Fatalf("private file before cleanup: %v", err)
	}
	if err := restored.Erase(ctx, visitor); err != nil {
		t.Fatal(err)
	}
	if err := restored.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("private file after cleanup: %v", err)
	}
}

func TestSupportArchive(t *testing.T) {
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	store := pgtest.Store(t, db)
	cutoff := time.Now().UTC()
	if _, err := db.Exec(ctx, `WITH c AS (INSERT INTO commerce.support_conversations(visitor_hash,version,needs_reply) VALUES (sha256('secret'),1,true) RETURNING id),
 f AS (INSERT INTO commerce.support_files(id,mime,size_bytes,sha256,expires_at) VALUES (gen_random_uuid(),'application/pdf',5,sha256('bytes'),now()+interval '30 days') RETURNING id)
 INSERT INTO commerce.support_messages(conversation_id,seq,actor_kind,actor_id,action,body,file_id,client_key,digest)
 SELECT c.id,1,'guest',c.id,'message','receipt',f.id,'key',sha256('message') FROM c,f;
 INSERT INTO commerce.support_origins SELECT id,1,2,0,'DE','de' FROM commerce.support_conversations;
 INSERT INTO commerce.support_records SELECT id,1,1,'staff',gen_random_uuid(),'key',sha256('k'),'size','',ARRAY['question'],'receipt','sales',now(),'open','reply',now() FROM commerce.support_conversations;
 INSERT INTO commerce.support_daily VALUES(current_date-1,5,3,1,10,100);
 UPDATE commerce.support_capacity SET version=1, retention_days=180;
 UPDATE commerce.support_duty SET version=1,paused=true`); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	n, err := writeNativeCommerce(ctx, sqlc.New(db), store, cutoff, &out)
	if err != nil || n != 8 || !bytes.Contains(out.Bytes(), []byte("receipt")) || bytes.Contains(out.Bytes(), []byte("visitor_hash")) {
		t.Fatalf("archive: %d %v", n, err)
	}
	supportDisk(t)
	var items []MediaFile
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var err error
		items, err = mediaInventory(ctx, tx, store, cutoff)
		return err
	}); err != nil || len(items) != 1 || items[0].Valid(uuid.New()) {
		t.Fatal(items, err)
	}
	lib := Library{}
	if err := lib.Install(ctx, store, items[0], []byte("bytes")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := lib.CopyVerified(ctx, store, items[0], &buf); err != nil || buf.String() != "bytes" {
		t.Fatal(err)
	}
	if err := lib.Install(ctx, store, items[0], []byte("wrong")); err == nil {
		t.Fatal("accepted altered attachment")
	}
	if _, err = db.Exec(ctx, `DELETE FROM commerce.support_conversations;DELETE FROM commerce.support_files;DELETE FROM commerce.support_daily;UPDATE commerce.support_capacity SET version=0, retention_days=90;UPDATE commerce.support_duty SET paused=false,version=0`); err != nil {
		t.Fatal(err)
	}
	if err = restoreNativeCommerce(ctx, exitrestore.New(db), store, cutoff, bytes.NewReader(out.Bytes()), n); err != nil {
		t.Fatal(err)
	}
	var second bytes.Buffer
	if _, err = writeNativeCommerce(ctx, sqlc.New(db), store, cutoff, &second); err != nil || !bytes.Equal(out.Bytes(), second.Bytes()) {
		t.Fatalf("support history changed: %v", err)
	}
}

// The two private stores can contain unrelated files with the same UUID.
func TestPrivateSupportAndDownloadInventory(t *testing.T) {
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	store := pgtest.Store(t, db)
	id := uuid.New()
	supportDisk(t)
	if _, err := db.Exec(ctx, `WITH c AS (
 INSERT INTO commerce.support_conversations(visitor_hash,version,needs_reply) VALUES (sha256('guest'),1,true) RETURNING id),
 f AS (INSERT INTO commerce.support_files(id,mime,size_bytes,sha256,expires_at) VALUES ($1,'application/pdf',4,sha256('chat'),now()+interval '1 day') RETURNING id),
 d AS (INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES ($1,'book.pdf',4,encode(sha256('book'),'hex')))
 INSERT INTO commerce.support_messages(conversation_id,seq,actor_kind,actor_id,action,body,file_id,client_key,digest)
 SELECT c.id,1,'guest',c.id,'message','help',f.id,'key',sha256('msg') FROM c,f`, id); err != nil {
		t.Fatal(err)
	}
	var items []MediaFile
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var e error
		items, e = mediaInventory(ctx, tx, store, time.Now().UTC())
		return e
	}); err != nil || len(items) != 2 {
		t.Fatal(items, err)
	}
	lib := Library{}
	payloads := map[string]string{
		"private/support/" + store.String() + "/" + id.String():                   "chat",
		fmt.Sprintf("private/downloads/%s/%x", id, sha256.Sum256([]byte("book"))): "book",
	}
	for _, item := range items {
		data, ok := payloads[item.ArchivePath()]
		if !ok {
			t.Fatal(item.ArchivePath())
		}
		if err := lib.Install(ctx, store, item, []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range items {
		var buf bytes.Buffer
		if err := lib.CopyVerified(ctx, store, item, &buf); err != nil {
			t.Fatal(err)
		}
		if buf.String() != payloads[item.ArchivePath()] {
			t.Fatal("wrong file source")
		}
		delete(payloads, item.ArchivePath())
	}
}

func TestRetryInstallingSupportAttachment(t *testing.T) {
	ctx := t.Context()
	assets := supportDisk(t)
	t.Setenv("MERQA_MANAGED_MEDIA", "1")
	t.Setenv("MERQA_SUPPORT_STORAGE", "private-disk")
	store, file := uuid.New(), uuid.New()
	install := func(body []byte) error {
		m := MediaFile{Key: "support/" + store.String() + "/" + file.String(), SHA256: fmt.Sprintf("%x", sha256.Sum256(body)), Size: int64(len(body))}
		return (Library{}).Install(ctx, store, m, body)
	}
	data := []byte("original")
	for range 2 {
		if err := install(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := install([]byte("conflict")); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("expected a conflict, got %v", err)
	}
	got, err := os.ReadFile(filepath.Join(assets+".private", "support", store.String(), file.String()))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("changed original", err)
	}
}
