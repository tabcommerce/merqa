package storeexit

import (
	"archive/zip"
	"bytes"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func TestTranslationsBundleHistoricalSources(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	old := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	source := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	revision := uuid.New()
	cutoff := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, fixture := range []struct {
		store, source                uuid.UUID
		market, locale, field, value string
		rows                         int
	}{{store, source, "", "fr_FR", "title", "Crème", 65}, {store, old, "ca", "", "description", "<p>Historic</p>", 1}} {
		_, err := db.Exec(ctx, `INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision) SELECT $1, 'product', i, $2, $3, $4, $5, repeat('a',64), $6 FROM generate_series(1,$7::int) i`, fixture.source, fixture.market, fixture.locale, fixture.field, fixture.value, revision, fixture.rows)
		if err != nil {
			t.Fatal(err)
		}
	}
	// Two cleared slugs in the same scope keep revisions, not competing slug claims.
	if _, err := db.Exec(ctx, `UPDATE commerce.translation_fields SET field='slug',value='' WHERE source_id=$1 AND object_id IN (1,2)`, source); err != nil {
		t.Fatal(err)
	}
	export := func(id uuid.UUID, want int64) []byte {
		t.Helper()
		var archive bytes.Buffer
		count, err := WriteTranslations(ctx, sqlc.New(db), id, cutoff, &archive)
		if err != nil || count != want {
			t.Fatalf("wrong translation ZIP, count=%d, err=%v", count, err)
		}
		return archive.Bytes()
	}
	archive := export(store, 66)

	z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil || len(z.File) != 1 || z.File[0].Name != "fields.ndjson" || z.File[0].Method != zip.Store {
		t.Fatalf("unexpected ZIP: %v", err)
	}
	f, err := z.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	inner, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	// Independent v1 fixture, including the API encoder's escaping and field order.
	var golden strings.Builder
	golden.WriteString("{\"version\":1}\n")
	row := func(s uuid.UUID, id int, market, locale, field, encoded string) string {
		return fmt.Sprintf(`{"source_id":%q,"object_type":"product","object_id":%d,"market_id":%q,"locale":%q,"field":%q,"value":"%s","source_digest":%q,"revision":%q}`+"\n", s, id, market, locale, field, encoded, strings.Repeat("a", 64), revision)
	}
	golden.WriteString(row(old, 1, "ca", "", "description", `\u003cp\u003eHistoric\u003c/p\u003e`))
	for i := 1; i <= 2; i++ {
		golden.WriteString(row(source, i, "", "fr_FR", "slug", ""))
	}
	for i := 3; i <= 65; i++ {
		golden.WriteString(row(source, i, "", "fr_FR", "title", "Crème"))
	}
	golden.WriteString("{\"fields\":66}\n")
	if string(inner) != golden.String() {
		t.Fatal("fields.ndjson differs from canonical API format")
	}
	restore := func(id uuid.UUID, data []byte, count int64) error {
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			return RestoreTranslations(ctx, exitrestore.New(tx), id, cutoff, bytes.NewReader(data), count)
		})
	}
	if err := restore(pgtest.Store(t, db), archive, 66); err == nil {
		t.Fatal("restored another tenant's member")
	}
	if err := restore(store, archive, 66); err == nil {
		t.Fatal("merged nonpristine translations")
	}
	if _, err := db.Exec(ctx, `DELETE FROM commerce.translation_fields`); err != nil {
		t.Fatal(err)
	}
	wrap := func(payload string, method uint16, names ...string) []byte {
		t.Helper()
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		for _, name := range names {
			w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: method, Modified: cutoff, Comment: "Offline copy"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(w, payload); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	pack := func(payload string) []byte { return wrap(payload, zip.Store, "fields.ndjson") }
	badSlugs := strings.Replace(golden.String(), row(source, 64, "", "fr_FR", "title", "Crème"), row(source, 64, "ca", "", "slug", "same"), 1)
	badSlugs = strings.Replace(badSlugs, row(source, 65, "", "fr_FR", "title", "Crème"), row(source, 65, "", "fr_FR", "slug", "same"), 1)
	for _, tc := range []struct {
		name  string
		data  []byte
		count int64
	}{
		{"bad NDJSON trailer", pack(strings.Replace(golden.String(), `{"fields":66}`, `{"fields":65}`, 1)), 66},
		{"bad checksum", bytes.Replace(archive, []byte("Historic"), []byte("Archival"), 1), 66},
		{"truncated directory", archive[:len(archive)-1], 66},
		{"trailing bytes", append(bytes.Clone(archive), 0), 66},
		{"wrong manifest rows", archive, 65},
		{"unexpected ZIP entry", wrap(golden.String(), zip.Store, "wrong.ndjson"), 66},
		{"repeated ZIP entry", wrap(golden.String(), zip.Store, "fields.ndjson", "fields.ndjson"), 66},
		{"compressed ZIP entry", wrap(golden.String(), zip.Deflate, "fields.ndjson"), 66},
		{"overlapping slug scopes", pack(badSlugs), 66},
		{"invalid sparse scope", pack(strings.Replace(golden.String(), `"market_id":"ca"`, `"market_id":""`, 1)), 66},
		{"invalid HTML", pack(strings.Replace(golden.String(), "Historic", `\u003cscript\u003ebad()\u003c/script\u003e`, 1)), 66},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := restore(store, tc.data, tc.count); err == nil {
				t.Fatal("accepted invalid member")
			}
			var n int
			if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.translation_fields`).Scan(&n); err != nil || n != 0 {
				t.Fatalf("failed restore left rows: %d, %v", n, err)
			}
		})
	}
	// Container metadata is not an NDJSON invariant. The whole-bundle owner
	// separately re-exports and compares the authenticated canonical ZIP. A
	// sparse file exercises a real ZIP64 directory without a multi-GB fixture.
	spool, err := os.CreateTemp(t.TempDir(), "translations")
	if err != nil {
		t.Fatal(err)
	}
	defer spool.Close()
	const start, padding = 17, 1 << 32
	if _, err := spool.Seek(start+padding, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	large := zip.NewWriter(spool)
	large.SetOffset(padding)
	zw, err := large.CreateHeader(&zip.FileHeader{Name: "fields.ndjson", Method: zip.Store, Modified: cutoff})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write(inner); err != nil {
		t.Fatal(err)
	}
	if err := large.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := spool.Seek(start, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return RestoreTranslations(ctx, exitrestore.New(tx), store, cutoff, spool, 66) }); err != nil {
		t.Fatal(err)
	}
	if pos, err := spool.Seek(0, io.SeekCurrent); pos != start || err != nil {
		t.Fatalf("spool offset changed: %d, %v", pos, err)
	}
	if !bytes.Equal(archive, export(store, 66)) {
		t.Fatal("translation ZIP changed after restore")
	}

}

func TestTranslationsRoundTripAllObjectTypes(t *testing.T) {
	f := newArchiveFixture(t)
	ctx := t.Context()
	store := pgtest.Store(t, f.db)
	theme, revision := uuid.New(), uuid.New()
	const path = "config/content.fr_FR.json"
	body := []byte(`{"home":{"settings":{"heading":"Été"}}}`)
	f.exec(`INSERT INTO commerce.translation_fields SELECT $1,k,1,'','fr_FR','title',k,repeat('a',64),gen_random_uuid()
 FROM unnest(ARRAY['product','product_variant','merqa_collection','page']) k`, store)
	f.exec("INSERT INTO themes(id,name,role,version) VALUES($1,'Summer','main',1)", theme)
	f.exec("INSERT INTO theme_blobs(sha256,body) VALUES(sha256($1::bytea),$1)", body)
	f.exec(`WITH rev AS (INSERT INTO theme_revisions(id,theme_id,theme_version,source,digest)
 VALUES($1,$2,1,'save',sha256(convert_to($3,'UTF8')||decode('00','hex')||sha256($4::bytea))) RETURNING id) INSERT INTO theme_revision_files(revision_id,path,sha256,size) SELECT id,$3,sha256($4::bytea),octet_length($4::bytea) FROM rev`, revision, theme, path, body)
	f.exec("INSERT INTO theme_files(theme_id,path,sha256,size) VALUES($1,$2,sha256($3::bytea),octet_length($3::bytea))", theme, path, body)
	bundle, err := WriteBundle(ctx, f.db, store, t.TempDir(), f.builder.Reviews)
	if err != nil {
		t.Fatal(err)
	}
	restored := pgtest.PristinePool(t)
	if err := RestoreBundle(ctx, restored, store, bundle, filepath.Join(t.TempDir(), "objects")); err != nil {
		t.Fatal(err)
	}
	var result []byte
	if err := restored.QueryRow(ctx, "SELECT b.body FROM theme_files f JOIN theme_blobs b USING(sha256) WHERE f.theme_id=$1 AND f.path=$2", theme, path).Scan(&result); err != nil || !bytes.Equal(body, result) {
		t.Fatalf("theme content %q: %v", result, err)
	}
	var before, after bytes.Buffer
	n, err := WriteTranslations(ctx, sqlc.New(f.db), store, time.Time{}, &before)
	if err != nil || n != 4 {
		t.Fatalf("source rows %d: %v", n, err)
	}
	if _, err = WriteTranslations(ctx, sqlc.New(restored), store, time.Time{}, &after); err != nil || !bytes.Equal(before.Bytes(), after.Bytes()) {
		t.Fatalf("restored fields differ: %v", err)
	}
}

// The member lists fields by source, object type, object, market, language and field, compared bytewise,
// whatever the page boundaries: 1000 rows or 4 MiB of values, across object types and sources.
func TestTranslationsBundlePagesKeepMemberOrder(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	old := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	insert := func(source uuid.UUID, kind, market, locale, field, value string, from, to int) {
		t.Helper()
		if _, err := db.Exec(ctx, `INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
SELECT $1,$2,i,$3,$4,$5,$6,repeat('a',64),gen_random_uuid() FROM generate_series($7::int,$8::int) i`, source, kind, market, locale, field, value, from, to); err != nil {
			t.Fatal(err)
		}
	}
	// One object type past a row page, with markets whose bytewise order differs from a dictionary's.
	for _, market := range []string{"b", "B", "_b", "a-1", "A"} {
		insert(store, "product", market, "fr_FR", "title", "Titre", 1, 300)
		insert(store, "product", market, "", "description", "<p>Texte</p>", 1, 300)
	}
	// Values that fill a page by size long before 1000 rows.
	insert(store, "page", "", "de_DE", "content", strings.Repeat("ä", 100000), 1, 45)
	insert(store, "post", "", "de_DE", "title", "Titel", 7, 7)
	insert(old, "product_variant", "ca", "", "title", "Historic", 1, 3)
	insert(old, "product", "ca", "", "title", "Historic", 1, 3)

	want, err := db.Query(ctx, `SELECT source_id::text||'/'||object_type||'/'||object_id||'/'||market_id||'/'||locale||'/'||field||'/'||md5(value)
FROM commerce.translation_fields ORDER BY source_id,object_type COLLATE "C",object_id,market_id COLLATE "C",locale COLLATE "C",field COLLATE "C"`)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := pgx.CollectRows(want, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	count, err := WriteTranslations(ctx, sqlc.New(db), store, time.Now(), &archive)
	if err != nil || count != int64(len(expected)) || count != 5*600+45+1+6 {
		t.Fatalf("exported %d of %d fields: %v", count, len(expected), err)
	}
	lines := bytes.Split(bytes.TrimSuffix(translationLines(t, archive.Bytes()), []byte("\n")), []byte("\n"))
	if len(lines) != len(expected)+2 {
		t.Fatalf("%d lines for %d fields", len(lines), len(expected))
	}
	for i, line := range lines[1 : len(lines)-1] {
		var f translationField
		if err := json.Unmarshal(line, &f); err != nil {
			t.Fatal(err)
		}
		got := fmt.Sprintf("%s/%s/%d/%s/%s/%s/%x", f.SourceID, f.ObjectType, f.ObjectID, f.MarketID, f.Locale, f.Field, md5.Sum([]byte(f.Value)))
		if got != expected[i] {
			t.Fatalf("field %d is %s, want %s", i, got, expected[i])
		}
	}
}
