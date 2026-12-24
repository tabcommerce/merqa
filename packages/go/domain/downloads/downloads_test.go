package downloads

import (
	"os"
	"path/filepath"

	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/downloads/internal/filedb"
	"tabcommerce.io/platform/pgtest"
)

func TestDownloadLimit(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	var grant uuid.UUID
	err := db.QueryRow(ctx, `WITH f AS (INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES(gen_random_uuid(),'test.zip',10,repeat('a',64)) RETURNING id),
 o AS (INSERT INTO commerce.orders(order_state,funds_state,paid_at) VALUES('completed','paid',now()) RETURNING id),
 l AS (INSERT INTO commerce.order_lines(order_id,quantity) SELECT id,1 FROM o RETURNING id)
 INSERT INTO commerce.download_grants(line_id,file_id,max_downloads) SELECT l.id,f.id,1 FROM l,f RETURNING id`).Scan(&grant)
	if err != nil {
		t.Fatal(err)
	}

	ch := make(chan uuid.UUID, 2)
	for range 2 {
		go func() {
			id := uuid.New()
			if _, e := reserve(ctx, db, filedb.ReserveParams{Attempt: id, GrantID: grant}); e != nil {
				id = uuid.Nil
			}
			ch <- id
		}()
	}
	a, b := <-ch, <-ch
	if (a == uuid.Nil) == (b == uuid.Nil) {
		t.Fatal("expected one reservation")
	}
	if a == uuid.Nil {
		a = b
	}
	if _, e := reserve(ctx, db, filedb.ReserveParams{Attempt: a, GrantID: grant}); !errors.Is(e, ErrDenied) {
		t.Fatalf("second stream started before first completed: %v", e)
	}
}

func TestTransferRetryAndRevocation(t *testing.T) {
	t.Setenv("ASSETS_DIR", t.TempDir()+"/assets")
	ctx := t.Context()
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	data := []byte("%PDF-1.5\n" + strings.Repeat("A", 130000) + "\n%%EOF")
	file, err := Upload(ctx, db, uuid.New(), "guide.pdf", bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(os.Getenv("ASSETS_DIR")+".private", "downloads")
	paths, err := os.ReadDir(private)
	if err != nil || len(paths) != 1 {
		t.Fatalf("want one private object: %v %v", paths, err)
	}
	stored := filepath.Join(private, paths[0].Name())
	if info, err := os.Stat(stored); err != nil || info.Mode().Perm() != 0600 || info.Size() != int64(len(data)) {
		t.Fatalf("private permissions or size: %v %v", info, err)
	}
	var id uuid.UUID
	err = db.QueryRow(ctx, `WITH o AS (INSERT INTO commerce.orders(order_state,funds_state,paid_at) VALUES('completed','captured',now()) RETURNING id),
 l AS (INSERT INTO commerce.order_lines(order_id,quantity) SELECT id,1 FROM o RETURNING id)
 INSERT INTO commerce.download_grants(line_id,file_id,max_downloads) SELECT id,$1,1 FROM l RETURNING id`, file.ID).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	attempt := uuid.New()
	if err = os.WriteFile(stored, bytes.Repeat([]byte{'X'}, len(data)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Open(ctx, db, id, attempt, "", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("corrupt private object: %v", err)
	}
	if err = os.WriteFile(stored, data, 0600); err != nil {
		t.Fatal(err)
	}
	transfer, err := Open(ctx, db, id, attempt, "127.0.0.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = transfer.WriteTo(failingWriter{}); err == nil {
		t.Fatal("interruption ignored")
	}
	var dst bytes.Buffer
	for range 2 {
		dst.Reset()
		transfer, err = Open(ctx, db, id, attempt, "127.0.0.1", "test")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = transfer.WriteTo(&dst); err != nil || !bytes.Equal(dst.Bytes(), data) {
			t.Fatal("download", err)
		}
	}
	if _, err = Open(ctx, db, id, uuid.New(), "", ""); !errors.Is(err, ErrDenied) {
		t.Fatal("limit", err)
	}
	if _, err := db.Exec(ctx, "UPDATE commerce.download_grants SET revoked_at=now()"); err != nil {
		t.Fatal(err)
	}
	if _, err = Open(ctx, db, id, attempt, "", ""); !errors.Is(err, ErrDenied) {
		t.Fatal("revocation", err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestDigitalVersionsAndVariantDelivery(t *testing.T) {
	t.Setenv("ASSETS_DIR", t.TempDir()+"/assets")
	ctx := t.Context()
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(1,'Book','book','variable','active');
 INSERT INTO commerce.product_variants(id,product_id,title,status) VALUES(2,1,'Print','publish'),(3,1,'Audio','publish');
 INSERT INTO commerce.orders(id,order_state,funds_state,paid_at) VALUES(1,'processing','paid',now()),(2,'processing','paid',now());
 INSERT INTO commerce.order_lines(id,order_id,product_id,variant_id,quantity) VALUES(1,1,1,2,1),(2,1,1,3,1),(3,2,1,2,1)`); err != nil {
		t.Fatal(err)
	}
	file := func(name string) DigitalFile {
		src := []byte("%PDF-1.4\n" + name + "\n%%EOF")
		f, err := Upload(ctx, db, uuid.New(), name+".pdf", bytes.NewReader(src), int64(len(src)))
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	v1, v2, audio, extra := file("v1"), file("v2"), file("audio"), file("extra")
	o := &DigitalAssignment{Offers: []DigitalOffer{{Files: []DigitalFile{v1}}, {VariantID: 2, Days: 1, Files: []DigitalFile{extra}}, {VariantID: 3, Override: true, Files: []DigitalFile{audio}}}}
	write := func(order int64) {
		t.Helper()
		if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			if err := Save(ctx, tx, 1, o); err != nil {
				return err
			}
			if order != 0 {
				return Snapshot(ctx, tx, order, "")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	write(1)
	o.Offers[0].Files = []DigitalFile{v2}
	write(2)
	check := func(order int64, want string) {
		t.Helper()
		var got string
		if err := db.QueryRow(ctx, "SELECT string_agg(name,',' ORDER BY line_id,name) FROM commerce.download_access WHERE order_id=$1", order).Scan(&got); err != nil || got != want {
			t.Fatalf("files: %q %v", got, err)
		}
	}
	check(1, "extra.pdf,v1.pdf,audio.pdf")
	check(2, "extra.pdf,v2.pdf")
	if _, err := db.Exec(ctx, "UPDATE commerce.orders SET paid_at=now()-interval '2 days' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	o.Original, o.Replacement = v1.ID, v2.ID
	write(0)
	check(1, "extra.pdf,v2.pdf,audio.pdf")
	report, err := Inspect(ctx, db, 1, uuid.Nil)
	if err != nil || len(report.Events) != 1 || len(report.Files) != 3 || report.Files[1].Status != "expired" || report.Files[2].Status != "ready" {
		t.Fatalf("%+v %v", report, err)
	}
	if _, err = Open(ctx, db, uuid.MustParse(report.Files[1].ID), uuid.New(), "", ""); !errors.Is(err, ErrDenied) {
		t.Fatalf("expired file accessible: %v", err)
	}
}

func TestDigitalPrivateBoundary(t *testing.T) {
	root := t.TempDir()
	public := filepath.Join(root, "assets")
	t.Setenv("ASSETS_DIR", public)
	if err := os.Mkdir(public, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(public, public+".private"); err != nil {
		t.Fatal(err)
	}
	if err := InstallObject(uuid.New(), strings.Repeat("a", 64), 3, strings.NewReader("abc")); err == nil {
		t.Fatal("accepted private storage inside public assets")
	}
	if files, err := os.ReadDir(public); err != nil || len(files) != 0 {
		t.Fatal("wrote to public tree", err)
	}
}

func TestPrivateSampleDownloads(t *testing.T) {
	t.Setenv("ASSETS_DIR", t.TempDir()+"/assets")
	ctx := t.Context()
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	data := []byte("%PDF-1.4\nprivate sample\n%%EOF")
	f, err := Upload(ctx, db, uuid.New(), "sample.pdf", bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var id uuid.UUID
	err = db.QueryRow(ctx, `WITH o AS (INSERT INTO commerce.orders(order_state,funds_state,payment_method,paid_at) VALUES('processing','paid','merqa_test',now()) RETURNING id),
 l AS (INSERT INTO commerce.order_lines(order_id,quantity) SELECT id,1 FROM o RETURNING id)
 INSERT INTO commerce.download_grants(line_id,file_id,max_downloads) SELECT id,$1,2 FROM l RETURNING id`, f.ID).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	run := func(sql string) {
		t.Helper()
		if _, err := db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		files, err := List(ctx, db, Scope{Purchase: 0, Buyer: 0, Address: "sample@example.test"})
		if err != nil || len(files) != 1 || files[0].Status != want {
			t.Fatalf("want %s got %+v %v", want, files, err)
		}
		stream, err := Open(ctx, db, id, uuid.New(), "", "")
		if want != "ready" {
			if !errors.Is(err, ErrDenied) {
				t.Fatalf("access should be denied: %v", err)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		var dst bytes.Buffer
		if _, err = stream.WriteTo(&dst); err != nil || !bytes.Equal(dst.Bytes(), data) {
			t.Fatalf("transfer %v", err)
		}
	}
	run(`UPDATE commerce.orders SET billing_address='{"email":"sample@example.test"}'`)
	check("unavailable")
	run("UPDATE stores SET samples_installed=true,password_enabled=true,sample_payment=true")
	check("ready")
	run("UPDATE commerce.orders SET funds_state='refunded'")
	check("unavailable")
	run("UPDATE commerce.orders SET funds_state='paid'")
	check("ready")
	check("exhausted")
	run("UPDATE commerce.download_grants SET used=0,revoked_at=now()")
	check("revoked")
	run("UPDATE commerce.download_grants SET revoked_at=NULL")
	run("UPDATE stores SET password_enabled=false")
	check("unavailable")
}
