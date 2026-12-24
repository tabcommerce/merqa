package downloads

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"io"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
)

func TestOrderAttachmentHistory(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	t.Setenv("ASSETS_DIR", filepath.Join(t.TempDir(), "assets"))
	var order, l1, l2, other int64
	if err := db.QueryRow(ctx, `WITH a AS (INSERT INTO commerce.orders(order_state) VALUES('processing'),('processing') RETURNING id),
 b AS (INSERT INTO commerce.order_lines(order_id,quantity,title) SELECT min(id),1,'Shirt' FROM a UNION ALL SELECT min(id),1,'Cap' FROM a RETURNING id)
 SELECT (SELECT min(id) FROM a),min(id),max(id),(SELECT max(id) FROM a) FROM b`).Scan(&order, &l1, &l2, &other); err != nil {
		t.Fatal(err)
	}
	body := []byte("%PDF-1.4\nproof\n%%EOF")
	save := func(o int64, m AttachmentChange, data []byte) (Attachment, error) {
		if data != nil {
			m.Filename = "design.pdf"
			m.Body = data
		}
		return SaveAttachment(ctx, db, o, "staff", m)
	}
	create := func(line int64, body []byte) Attachment {
		m := AttachmentChange{Key: uuid.New(), Line: line, Action: "upload"}
		a, e := save(order, m, body)
		if e != nil || a.Visible || a.Line != line {
			t.Fatal(a, e)
		}
		again, e := save(order, m, body)
		if e != nil || again.ID != a.ID {
			t.Fatal("retry", e)
		}
		if _, e = save(order, m, []byte("%PDF-1.5\nother\n%%EOF")); !errors.Is(e, ErrConflict) {
			t.Fatal("key reuse", e)
		}
		return a
	}
	a := create(l1, body)
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewGray(image.Rect(0, 0, 3, 4))); err != nil {
		t.Fatal(err)
	}
	imageFile, err := SaveAttachment(ctx, db, order, "staff", AttachmentChange{Key: uuid.New(), Line: l2, Action: "upload", Filename: "cap.png", Body: picture.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	document := create(0, []byte("%PDF-1.4\nInvoice\n%%EOF"))
	history, e := Attachments(ctx, db, order, false)
	if e != nil || len(history) != 3 {
		t.Fatal(history, e)
	}
	for _, row := range history {
		expected := map[uuid.UUID]Attachment{a.ID: a, imageFile.ID: imageFile, document.ID: document}[row.ID]
		if expected != row {
			t.Fatal("unexpected line binding", row)
		}
	}
	if imageFile.Line != l2 || imageFile.Mime != "image/png" || document.Line != 0 || a.Line != l1 {
		t.Fatal(history)
	}
	if _, e := save(other, AttachmentChange{Key: uuid.New(), Line: l1, Action: "upload"}, body); !errors.Is(e, ErrDenied) {
		t.Fatal("foreign line", e)
	}
	check := func(n int) {
		t.Helper()
		list, e := Attachments(ctx, db, order, true)
		if e != nil || len(list) != n {
			t.Fatal("buyer", list, e)
		}
	}
	check(0)
	edit := func(action string, data []byte, visible bool) {
		t.Helper()
		next, e := save(order, AttachmentChange{ID: a.ID, Key: uuid.New(), Expected: a.Revision, Action: action, Name: "Final", Visible: visible}, data)
		if e != nil || next.ID != a.ID || next.Revision != a.Revision+1 {
			t.Fatal(action, next, e)
		}
		a = next
	}
	edit("edit", nil, true)
	check(1)
	rev := a.Revision
	read := func(o, revision int64, buyer, ok bool) {
		t.Helper()
		_, stream, e := ReadAttachment(ctx, db, o, a.ID, revision, buyer)
		var data []byte
		if e == nil {
			defer stream.Close()
			data, e = io.ReadAll(stream)
		}
		if ok && (e != nil || !bytes.Equal(body, data)) || !ok && !errors.Is(e, ErrDenied) {
			t.Fatal("access", o, revision, buyer, e)
		}
	}
	read(order, rev, true, true)
	read(other, rev, true, false)
	peer := pgtest.IsolatedPool(t)
	pgtest.Store(t, peer)
	if _, _, err := ReadAttachment(ctx, peer, order, a.ID, rev, true); !errors.Is(err, ErrDenied) {
		t.Fatal("different store", err)
	}
	if _, _, err := ReadAttachment(ctx, db, order, uuid.New(), rev, true); !errors.Is(err, ErrDenied) {
		t.Fatal("unknown ID", err)
	}
	edit("edit", nil, false)
	check(0)
	read(order, rev, true, false)
	edit("upload", []byte("%PDF-1.7\nupdated\n%%EOF"), true)
	check(0)
	if a.Version != 2 {
		t.Fatal(a)
	}
	edit("edit", nil, true)
	check(1)
	read(order, rev, true, false)
	edit("remove", nil, false)
	check(0)
	read(order, rev, false, true)
	rows, e := Attachments(ctx, db, order, false)
	if e != nil || len(rows) != 8 {
		t.Fatal(rows, e)
	}
}

func TestAttachmentValidation(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if attachmentType("design.PNG", buf.Bytes()) != "image/png" {
		t.Fatal("PNG rejected")
	}
	for _, c := range []struct {
		name string
		body []byte
	}{
		{"bad.pdf", buf.Bytes()}, {"empty.png", nil}, {"truncated.png", buf.Bytes()[:len(buf.Bytes())-10]},
		{"unsafe.svg", []byte("<svg/>")}, {"../foo.png", buf.Bytes()}, {"too-large.pdf", make([]byte, MaxAttachmentBytes+1)},
	} {
		if attachmentType(c.name, c.body) != "" {
			t.Errorf("accepted %s", c.name)
		}
	}
	if (Attachment{Name: "Proof.exe", Mime: "image/png"}).DownloadName() != "Proof.exe.png" {
		t.Fatal("unsafe download name")
	}
}
