package customdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	domain "tabcommerce.io/domain/customdata"
	"tabcommerce.io/platform/pgtest"
)

// ownerFixture is a store with a product, a page, an article and a text field for each of those kinds.
type ownerFixture struct {
	t     *testing.T
	ctx   context.Context
	db    *pgxpool.Pool
	s     *Service
	actor audit.Actor
}

func newOwnerFixture(t *testing.T, usage UsageAdmission) ownerFixture {
	return newOwnerFixtureWith(t, Metaobjects{CursorRoot: "owner-delete-test", Usage: usage})
}

func newOwnerFixtureWith(t *testing.T, w Metaobjects) ownerFixture {
	t.Helper()
	db := pgtest.Pool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	f := ownerFixture{t: t, ctx: ctx, db: db, actor: audit.Actor{StoreID: pgtest.Store(t, db)}}
	w.DB = db
	f.s = New(Deps{Metaobjects: w})
	for _, stmt := range []string{
		`INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES (7,'Mug','mug','variable','active')`,
		`INSERT INTO commerce.product_variants(id,product_id,status) VALUES (8,7,'publish')`,
		`INSERT INTO commerce.content_entries(id,kind,title,slug,status) VALUES (21,'page','About','about','publish'),(22,'blog','News','news','publish')`,
		`INSERT INTO commerce.content_entries(id,kind,title,slug,status,blog_id) VALUES (23,'article','Hello','hello','publish',22)`,
		`INSERT INTO commerce.customers(id,email) VALUES (31,'ada@example.test')`,
	} {
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	for revision, kind := range []string{"product", "variant", "page", "article", "customer"} {
		var field CDFieldsGetResult
		create := fmt.Sprintf(`{"idempotency_key":"field-%s","expected_schema_revision":"%d","owner_type":%q,"namespace":"custom","key":"note","name":"Note","value_type":"single_line_text_field"}`, kind, revision, kind)
		if err := f.s.Write(ctx, f.actor, "fields/create", json.RawMessage(create), &field); err != nil {
			t.Fatalf("create %s field: %v", kind, err)
		}
	}
	return f
}

func (f ownerFixture) patch(kind string, id int64, key, value string) error {
	var doc, out CDMetafieldsGetResult
	owner := map[string]string{"owner_type": kind, "owner_id": fmt.Sprint(id)}
	if err := f.s.Read(f.ctx, f.actor.StoreID, "metafields/get", owner, &doc); err != nil {
		return err
	}
	body := fmt.Sprintf(`{"owner_type":%q,"owner_id":"%d","idempotency_key":%q,"expected_revision":%q,"expected_schema_revision":%q,"edit_token":%q,"operations":[{"op":"set","namespace":"custom","key":"note","value":%s}]}`,
		kind, id, key, doc.Revision, doc.SchemaRevision, doc.EditToken, value)
	return f.s.Write(f.ctx, f.actor, "metafields/patch", json.RawMessage(body), &out)
}

func (f ownerFixture) usage() (rows, bytes int64) {
	f.t.Helper()
	if err := f.db.QueryRow(f.ctx, `SELECT coalesce(max(used_rows),0), coalesce(max(used_bytes),0) FROM commerce.extension_usage`).Scan(&rows, &bytes); err != nil {
		f.t.Fatal(err)
	}
	return rows, bytes
}

func (f ownerFixture) documents() (n int) {
	f.t.Helper()
	if err := f.db.QueryRow(f.ctx, `SELECT count(*) FROM commerce.native_metafield_documents`).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// Deleting a product, variant, page, article or customer deletes its metafield document in the same
// transaction and gives its quota back; the document used to stay, counted and unreachable.
func TestOwnerDeleteTakesItsDocumentAndQuota(t *testing.T) {
	f := newOwnerFixture(t, domain.ApplyUsage)
	owners := []struct {
		kind   string
		id     int64
		value  string
		delete string
	}{
		{"variant", 8, `"8 oz <small> & sturdy"`, `DELETE FROM commerce.product_variants WHERE id=8`},
		{"product", 7, `"Stoneware, glazed: blue"`, `DELETE FROM commerce.products WHERE id=7`},
		{"article", 23, `"第一篇"`, `DELETE FROM commerce.content_entries WHERE id=23`},
		{"page", 21, `"Über uns"`, `DELETE FROM commerce.content_entries WHERE id=21`},
		{"customer", 31, `"VIP"`, `DELETE FROM commerce.customers WHERE id=31`},
	}
	for _, o := range owners {
		if err := f.patch(o.kind, o.id, "set-"+o.kind, o.value); err != nil {
			t.Fatalf("patch %s: %v", o.kind, err)
		}
	}
	rows, bytes := f.usage()
	var stored int64
	if err := f.db.QueryRow(f.ctx, `SELECT sum(commerce.custom_values_bytes(values_json)) FROM commerce.native_metafield_documents`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if rows != int64(len(owners)) || bytes != stored || f.documents() != len(owners) {
		t.Fatalf("charged %d rows %d bytes for %d documents the database sizes at %d bytes", rows, bytes, f.documents(), stored)
	}
	// A blog has no document and takes none with it.
	if _, err := f.db.Exec(f.ctx, `INSERT INTO commerce.content_entries(id,kind,title,slug,status) VALUES (24,'blog','Empty','empty','publish')`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(f.ctx, `DELETE FROM commerce.content_entries WHERE id=24`); err != nil || f.documents() != len(owners) {
		t.Fatalf("deleting a blog: %d documents %v", f.documents(), err)
	}
	for i, o := range owners {
		var size int64
		if err := f.db.QueryRow(f.ctx, `SELECT commerce.custom_values_bytes(values_json) FROM commerce.native_metafield_documents WHERE owner_type=$1 AND owner_id=$2`, o.kind, o.id).Scan(&size); err != nil {
			t.Fatalf("%s document: %v", o.kind, err)
		}
		if _, err := f.db.Exec(f.ctx, o.delete); err != nil {
			t.Fatalf("%s: %v", o.delete, err)
		}
		gotRows, gotBytes := f.usage()
		if left := len(owners) - i - 1; f.documents() != left || gotRows != int64(left) || gotBytes != bytes-size {
			t.Fatalf("after deleting the %s: %d documents, usage %d rows %d bytes (was %d bytes, document %d)", o.kind, f.documents(), gotRows, gotBytes, bytes, size)
		}
		bytes = gotBytes
		// The receipt of the patch no longer answers for the deleted owner.
		if err := f.patch(o.kind, o.id, "set-"+o.kind, o.value); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("patching the deleted %s: %v", o.kind, err)
		}
	}
	if bytes != 0 {
		t.Fatalf("%d bytes still charged with no document left", bytes)
	}
}

// commerce.custom_values_bytes is the size the API charges: the compact encoding Go writes.
func TestDatabaseSizesADocumentAsTheAPIChargesIt(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	for _, doc := range []string{
		`{}`, `{"custom":{}}`, `{"custom":{"a":"x"}}`,
		`{"custom":{"a":"<b>R&D</b>","b":[1,2.50,{"k":null,"l":[]}],"c":true},"shop":{"d":{"kind":"product","id":"7"}}}`,
		`{"custom":{"a":"line\nbreak\ttab \"quoted\" back\\slash","b":"é 你好 😀"}}`,
		`{"custom":{"a":"separator and these","b":", : {} []","c":[[],[[]],{}]}}`,
		`{"a":{"n":-0.0,"m":1e3,"l":[true,false,null,"",0]}}`,
	} {
		var size int64
		var stored string
		if err := db.QueryRow(ctx, `SELECT commerce.custom_values_bytes($1::jsonb), $1::jsonb::text`, doc).Scan(&size, &stored); err != nil {
			t.Fatal(err)
		}
		var values map[string]map[string]json.RawMessage
		if err := json.Unmarshal([]byte(stored), &values); err != nil {
			t.Fatal(err)
		}
		charged, err := json.Marshal(values)
		if err != nil {
			t.Fatal(err)
		}
		if size != int64(len(charged)) {
			t.Errorf("%s: database %d bytes, API %d (%s)", doc, size, len(charged), charged)
		}
	}
}

func waitingOn(t *testing.T, ctx context.Context, db *pgxpool.Pool, event string, done <-chan error) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; {
		select {
		case err := <-done:
			t.Fatalf("did not wait (%s): %v", event, err)
		case <-time.After(10 * time.Millisecond):
		}
		var waiting bool
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity
 WHERE datname = current_database() AND wait_event_type = 'Lock' AND wait_event = $1)`, event).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("nothing waited on %s", event)
		}
	}
}

// A patch that found the owner and a delete of that owner take the same lock: the delete waits for the
// patch's document and removes it. Before, the delete could finish first and leave the new document.
func TestOwnerDeleteWaitsForAPatchInFlight(t *testing.T) {
	inPatch, release := make(chan struct{}), make(chan struct{})
	hold := false
	f := newOwnerFixture(t, func(ctx context.Context, tx pgx.Tx, rows, bytes int64) error {
		if hold && rows > 0 {
			close(inPatch)
			<-release
		}
		return domain.ApplyUsage(ctx, tx, rows, bytes)
	})
	hold = true
	patched := make(chan error, 1)
	go func() { patched <- f.patch("product", 7, "racing", `"blue"`) }()
	select {
	case <-inPatch:
	case err := <-patched:
		t.Fatalf("patch ended early: %v", err)
	}
	deleted := make(chan error, 1)
	go func() {
		_, err := f.db.Exec(context.Background(), `DELETE FROM commerce.products WHERE id=7`)
		deleted <- err
	}()
	waitingOn(t, f.ctx, f.db, "advisory", deleted)
	close(release)
	if err := <-patched; err != nil {
		t.Fatalf("the patch that found the product: %v", err)
	}
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	if rows, bytes := f.usage(); f.documents() != 0 || rows != 0 || bytes != 0 {
		t.Fatalf("after the delete: %d documents, usage %d rows %d bytes", f.documents(), rows, bytes)
	}
}

// The other order: a patch that starts while the owner's delete is open waits, then finds no owner.
func TestPatchWaitsForAnOwnerDeleteInFlight(t *testing.T) {
	f := newOwnerFixture(t, domain.ApplyUsage)
	tx, err := f.db.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(f.ctx, `DELETE FROM commerce.content_entries WHERE id=21`); err != nil {
		t.Fatal(err)
	}
	patched := make(chan error, 1)
	go func() { patched <- f.patch("page", 21, "late", `"too late"`) }()
	waitingOn(t, f.ctx, f.db, "advisory", patched)
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-patched; !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("a patch for the deleted page: %v", err)
	}
	if rows, _ := f.usage(); f.documents() != 0 || rows != 0 {
		t.Fatalf("after the delete: %d documents, %d rows charged", f.documents(), rows)
	}
}

// A catalog write deletes a product under the catalog lock, and the delete trigger then asks for the
// custom-data lock. A product patch ends by taking the catalog lock (ProductFieldsChanged), so it takes
// that lock first; otherwise the two would wait for each other and PostgreSQL would abort one.
func TestProductPatchAndCatalogDeleteDoNotDeadlock(t *testing.T) {
	catalog := func(ctx context.Context, tx pgx.Tx) error { return sqlc.New(tx).LockNativeCatalogWrites(ctx) }
	f := newOwnerFixtureWith(t, Metaobjects{CursorRoot: "owner-delete-test", Usage: domain.ApplyUsage,
		ProductFieldsChanged: func(ctx context.Context, tx pgx.Tx, _ uuid.UUID, _ int64, _ []string) error { return catalog(ctx, tx) }})
	write, err := f.db.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = write.Rollback(context.Background()) }()
	if err := catalog(f.ctx, write); err != nil {
		t.Fatal(err)
	}
	patched := make(chan error, 1)
	go func() { patched <- f.patch("product", 7, "racing", `"blue"`) }()
	waitingOn(t, f.ctx, f.db, "advisory", patched)
	// The catalog write goes on to delete the product; nothing it needs is held by the waiting patch.
	if _, err := write.Exec(f.ctx, `SET LOCAL lock_timeout = '5s'; DELETE FROM commerce.products WHERE id=7`); err != nil {
		t.Fatalf("the delete under the catalog lock: %v", err)
	}
	if err := write.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-patched; !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("the patch for the deleted product: %v", err)
	}
	if f.documents() != 0 {
		t.Fatal("the deleted product left a document")
	}
}
