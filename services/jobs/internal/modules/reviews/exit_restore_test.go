package reviews

import (
	"fmt"

	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/platform/pgtest"
)

func TestRestoreExitPreservesFactsWithoutArmingWork(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store, source := pgtest.Store(t, db), uuid.New()
	header := fmt.Sprintf(`"source_id":%q`, source)
	record := func(id int, parent string) string {
		return fmt.Sprintf(`{%s,"id":%d,"product_id":17,"parent_id":%s,"purchase_binding":null,"import_key":null,"rating":0,"body":"text","title":"","author":"buyer","author_email":"","verified":false,"created_at":"2026-01-02T03:04:05.123456Z","status":"approved","version":3,"merchant_reply":false}`, header, id, parent)
	}
	digest := strings.Repeat("ab", 32)
	doc := fmt.Sprintf(`{"version":1,"store":%q,"records":[%s,%s,%s],"receipts":[{%s,"review_id":90,"operation_key":"persist","fingerprint":%q,"result":{}}],"media":[{%s,"review_id":90,"id":%q,"media_id":95,"content_type":"image/png","actual_bytes":42,"actual_sha256":%q,"approved_version":2}]}`, store, record(91, "90"), record(90, "null"), record(92, "null"), header, digest, header, uuid.New(), digest)
	dir := t.TempDir()
	write := func(doc string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "reviews.json"), []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(doc)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	// H's independently restored shared allocation already includes these 42 bytes.
	if _, err := tx.Exec(ctx, `INSERT INTO merchant_media_usage(allocated_bytes) values (110)`); err != nil {
		t.Fatal(err)
	}
	if err := RestoreExit(ctx, tx, store, dir); err != nil {
		t.Fatal(err)
	}
	for _, check := range []string{
		`select count(*)=3 and bool_and(created_at='2026-01-02T03:04:05.123456Z') from commerce.review_records`,
		`select count(*)=1 from commerce.review_records where parent_id=90 and id=91`,
		`select encode(fingerprint,'hex')=repeat('ab',32) from commerce.review_moderation_receipts`,
		`select state='ready' and staging_cleaned and not output_cleaned and approved_version=2 and body_bytes=actual_bytes and allocated_bytes=110 and media_id=95 and expires_at<now() from commerce.review_media_uploads join merchant_media_usage ON true`,
	} {
		var ok bool
		if err := tx.QueryRow(ctx, check).Scan(&ok); err != nil || !ok {
			t.Fatalf("check %s: %v %v", check, ok, err)
		}
	}
	var ok bool
	if err := tx.QueryRow(ctx, `select nextval('commerce.review_records_id_seq')>92 and nextval('commerce.review_media_uploads_media_id_seq')>95`).Scan(&ok); err != nil || !ok {
		t.Fatalf("generated identities: %v %v", ok, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	// Failures inside the supplied transaction must be reversible as one unit.
	for name, change := range map[string][2]string{
		"wrong store":          {store.String(), uuid.NewString()},
		"wrong parent source":  {header + `,"id":91`, fmt.Sprintf(`"source_id":%q,"id":91`, uuid.New())},
		"missing parent":       {`"parent_id":90`, `"parent_id":700`},
		"duplicate key":        {`"version":1,`, `"version":2,"version":1,`},
		"duplicate row column": {`"approved_version":2`, `"approved_version":1,"approved_version":2`},
		"duplicate record":     {`"id":92`, `"id":90`},
		"extra field":          {`"actual_bytes":42`, `"request_id":null,"actual_bytes":42`},
		"missing field":        {`"verified":false,`, ``},
		"uppercase digest":     {digest, strings.ToUpper(digest)},
	} {
		t.Run(name, func(t *testing.T) {
			write(strings.Replace(doc, change[0], change[1], 1))
			tx, err := db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			if err := RestoreExit(ctx, tx, store, dir); err == nil {
				t.Fatal("accepted malformed member")
			}
		})
	}
	write(doc)
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return RestoreExit(ctx, tx, store, dir) }); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return RestoreExit(ctx, tx, store, dir) }); err == nil {
		t.Fatal("accepted nonempty target")
	}
}

func nativeExec(t *testing.T, db *pgxpool.Pool, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}
