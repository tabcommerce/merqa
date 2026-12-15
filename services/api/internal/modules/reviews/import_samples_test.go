package reviews

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/modules/audit"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func parseImportSample(t *testing.T, name string) model.ImportFile {
	t.Helper()
	f, err := os.Open("../../../../../packages/go/domain/reviews/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out, err := model.ParseImport(f)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The CSV and Judge.me samples go from the parser into the store's own tables: products match in the
// native catalog (a variant SKU names its product), ratings, replies and verification are kept, photo
// links become private queued uploads, a repeated file and the same review in another format write
// nothing twice, and a bad row is reported without failing its batch.
func TestCSVAndJudgeMeSamplesImportIntoStore(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	other := pgtest.IsolatedPool(t)
	var mug int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,product_kind,status) VALUES('Stoneware mug','stoneware-mug','variable','active') RETURNING id`).Scan(&mug); err != nil {
		t.Fatal(err)
	}
	var variant int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.product_variants(product_id,sku) VALUES($1,'MUG-1') RETURNING id`, mug).Scan(&variant); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,product_kind,status,sku) VALUES(7,'Plate','plate','simple','draft','PLATE')`); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,product_kind,status,sku) VALUES(8,'Foreign mug','stoneware-mug','simple','active','MUG-1')`); err != nil {
		t.Fatal(err)
	}
	var gets, puts atomic.Int32
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		gets.Add(1)
		w.Write([]byte("\x89PNG\r\n\x1a\n"))
	}))
	defer origin.Close()
	stage := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { puts.Add(1); w.WriteHeader(http.StatusNoContent) }))
	defer stage.Close()
	issuer := MediaIssuer{DB: db, Quota: func(context.Context, uuid.UUID) (int64, error) { return 1 << 20, nil }, TxLimit: func(context.Context, pgx.Tx, uuid.UUID) (int64, error) { return 1 << 20, nil },
		Stage: assetstore.R2{Endpoint: stage.URL, HTTP: stage.Client(), Bucket: "private", AccessKeyID: "stage-signer", SecretAccessKey: "server-only"}}
	scope := NativeScope(store)
	photos := NewImportPhotos(issuer, scope)
	// The samples name a CDN host; the test server's certificate is issued for example.com.
	transport := importPhotoTestTransport(origin)
	transport.TLSClientConfig.ServerName = "example.com"
	photos.transport = transport
	records := RecordStore{db}
	run := func(rows []ImportRow, dry bool) []ImportResult {
		t.Helper()
		out, err := records.Import(ctx, scope, ImportRequest{DryRun: dry, Rows: rows}, CatalogProducts(db), photos)
		if err != nil || len(out) != len(rows) {
			t.Fatalf("import: %+v %v", out, err)
		}
		return out
	}
	count := func(query string, args ...any) (n int) {
		t.Helper()
		if err := db.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	merqa := parseImportSample(t, "merqa-reviews.csv")
	for i, r := range run(merqa.Rows, true) {
		if r.Outcome != "ready" || r.ProductID != mug || r.Line != merqa.Rows[i].Line {
			t.Fatalf("check row %d: %+v", i, r)
		}
	}
	if count(`SELECT count(*) FROM commerce.review_records WHERE true`) != 0 || gets.Load() != 0 {
		t.Fatal("the check wrote a review or fetched a photo")
	}
	first := run(merqa.Rows, false)
	for i, r := range first {
		if r.Outcome != "created" || r.ProductID != mug || r.ReviewID < 1 {
			t.Fatalf("import row %d: %+v", i, r)
		}
	}
	// Image references: both photo links of the first row were fetched once and staged privately,
	// queued for validation; nothing is public and no URL is stored.
	if gets.Load() != 2 || puts.Load() != 2 || !strings.Contains(strings.Join(first[0].Warnings, " "), "await validation") || len(first[1].Warnings) != 0 {
		t.Fatalf("photo intake: gets=%d puts=%d warnings=%v", gets.Load(), puts.Load(), first[0].Warnings)
	}
	if n := count(`SELECT count(*) FROM commerce.review_media_uploads WHERE source_id=$1 AND review_id=$2 AND state='queued' AND approved_version=0 AND content_type='image/png'`, store, first[0].ReviewID); n != 2 {
		t.Fatalf("queued photos of the first review: %d", n)
	}
	if count(`SELECT count(*) FROM commerce.review_public_media WHERE true`) != 0 {
		t.Fatal("an unvalidated imported photo is public")
	}
	var rating int16
	var title, body, author, email, status string
	var verified bool
	var day string
	if err := db.QueryRow(ctx, `SELECT rating,title,body,author,author_email,status,verified,to_char(created_at AT TIME ZONE 'UTC','YYYY-MM-DD') FROM commerce.review_records WHERE source_id=$1 AND id=$2`, store, first[0].ReviewID).
		Scan(&rating, &title, &body, &author, &email, &status, &verified, &day); err != nil {
		t.Fatal(err)
	}
	if rating != 5 || title != "Great" || body != "Lovely mug,\nholds heat" || author != "Ada Buyer" || email != "ada@example.test" || status != "approved" || !verified || day != "2025-04-01" {
		t.Fatalf("stored review: %d %q %q %q %q %s %t %s", rating, title, body, author, email, status, verified, day)
	}
	if n := count(`SELECT count(*) FROM commerce.review_records WHERE parent_id=$1 AND merchant_reply AND body='Thanks!' AND rating=0`, first[0].ReviewID); n != 1 {
		t.Fatalf("store reply of the first review: %d", n)
	}
	ratings := func() string {
		t.Helper()
		var s string
		if err := db.QueryRow(ctx, `SELECT coalesce(string_agg(rating::text,',' ORDER BY rating),'') FROM commerce.review_records WHERE parent_id IS NULL`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if got := ratings(); got != "3,4,5" {
		t.Fatalf("ratings after the first file: %s", got)
	}

	// The same file again writes nothing and fetches nothing.
	for i, r := range run(merqa.Rows, false) {
		if r.Outcome != "exists" || r.ReviewID != first[i].ReviewID {
			t.Fatalf("repeat row %d: %+v", i, r)
		}
	}
	if got := ratings(); got != "3,4,5" || gets.Load() != 2 || puts.Load() != 2 {
		t.Fatalf("a repeated import changed the store: ratings=%s gets=%d puts=%d", got, gets.Load(), puts.Load())
	}

	// Judge.me: products by handle; its third review is the CSV's third review and is not written again.
	judgeme := parseImportSample(t, "judgeme-export.csv")
	second := run(judgeme.Rows, false)
	if second[0].Outcome != "created" || second[1].Outcome != "created" || second[2].Outcome != "exists" || second[2].ReviewID != first[2].ReviewID || second[0].ProductID != mug {
		t.Fatalf("judge.me import: %+v", second)
	}
	if got := ratings(); got != "3,4,4,5,5" {
		t.Fatalf("ratings after both files: %s", got)
	}
	if n := count(`SELECT count(*) FROM commerce.review_records WHERE parent_id=$1 AND merchant_reply AND body='We are glad'`, second[0].ReviewID); n != 1 {
		t.Fatalf("judge.me reply: %d", n)
	}
	if n := count(`SELECT count(*) FROM commerce.review_media_uploads WHERE review_id=$1 AND state='queued'`, second[0].ReviewID); n != 2 || gets.Load() != 4 {
		t.Fatalf("judge.me photos: %d queued, %d fetched", n, gets.Load())
	}
	var peerCount int
	if err := other.QueryRow(ctx, `SELECT count(*) FROM commerce.review_records`).Scan(&peerCount); err != nil || peerCount != 0 {
		t.Fatal("an import reached another store")
	}

	// Error rows: the parser reports the unreadable lines; of the rows it passes on, one names a
	// product the store does not have and is reported by line without failing the rest of the batch.
	malformed := parseImportSample(t, "malformed-rows.csv")
	if len(malformed.Problems) != 7 || len(malformed.Rows) != 2 {
		t.Fatalf("malformed sample: %+v", malformed)
	}
	unknown := malformed.Rows[1]
	unknown.Product = ImportProduct{SKU: "NOT-IN-STORE"}
	unknown.Line, unknown.Key = 99, model.ImportKey(unknown)
	broken := malformed.Rows[0]
	broken.Line, broken.Rating = 100, 9
	mixed := run([]ImportRow{malformed.Rows[0], unknown, broken, malformed.Rows[1]}, false)
	if mixed[0].Outcome != "created" || mixed[0].ProductID != 7 || mixed[3].Outcome != "created" ||
		mixed[1].Outcome != "invalid" || mixed[1].Field != "product" || mixed[1].Line != 99 || mixed[1].Error == "" ||
		mixed[2].Outcome != "invalid" || mixed[2].Field != "rating" || mixed[2].Line != 100 {
		t.Fatalf("mixed batch: %+v", mixed)
	}
	if got := ratings(); got != "2,3,4,4,5,5,5" {
		t.Fatalf("ratings after the mixed batch: %s", got)
	}
}

// Product references: a product or variant ID, a product or variant SKU, or a handle name one
// product of this store; a reference that fits two products matches none.
func TestImportProductsResolveInTheNativeCatalog(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	other := pgtest.IsolatedPool(t)
	if _, err := other.Exec(t.Context(), `INSERT INTO commerce.products(id,title,slug,product_kind,status,sku) VALUES
		(21,'Foreign','tee','simple','active','CAP')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,product_kind,status,sku) VALUES
		(11,'Tee','tee','variable','active',NULL), (12,'Cap','cap','simple','archived','CAP'), (13,'Twin','twin','simple','active','DUP'), (14,'Twin 2','twin-2','simple','active','DUP')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.product_variants(id,product_id,sku) VALUES(15,11,'TEE-S'), (16,11,'TEE-M')`); err != nil {
		t.Fatal(err)
	}
	refs := []ImportProduct{{ID: 11}, {ID: 16}, {SKU: "TEE-S"}, {SKU: "CAP"}, {Handle: "tee"}, {SKU: "DUP"}, {ID: 21}, {Handle: "missing"}, {ID: 12, SKU: "TEE-S"}}
	got, err := CatalogProducts(db)(ctx, NativeScope(store), refs)
	if err != nil {
		t.Fatal(err)
	}
	want := map[ImportProduct]int64{{ID: 11}: 11, {ID: 16}: 11, {SKU: "TEE-S"}: 11, {SKU: "CAP"}: 12, {Handle: "tee"}: 11, {SKU: "DUP"}: 0, {ID: 12, SKU: "TEE-S"}: 12}
	if len(got) != len(want) {
		t.Fatalf("matches %+v, want %+v", got, want)
	}
	for ref, id := range want {
		if got[ref] != id {
			t.Errorf("%+v resolved to %d, want %d", ref, got[ref], id)
		}
	}
}

// The service imports as the signed-in member's store and records the batch in the activity log.
func TestServiceImportUsesTheMembersStore(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(7,'Plate','plate','simple','active')`); err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{DB: db, Audit: audit.New(audit.Deps{DB: db})})
	rows := parseImportSample(t, "malformed-rows.csv").Rows
	rows[0].Photos = []string{"https://cdn.example.test/a.jpg"}
	out, err := svc.Import(ctx, audit.Actor{StoreID: store}, ImportRequest{Status: "hold", Rows: rows})
	if err != nil || len(out) != 2 || out[0].Outcome != "created" || out[1].Outcome != "created" || len(out[0].Warnings) != 1 {
		t.Fatalf("service import: %+v %v", out, err)
	}
	list, err := svc.List(ctx, store, Filter{Status: "hold"})
	if err != nil || list.Total != 2 || list.Items[0].Status != "unapproved" {
		t.Fatalf("held imports: %+v %v", list, err)
	}
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action='review.import'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("activity log entries: %d %v", n, err)
	}
}
