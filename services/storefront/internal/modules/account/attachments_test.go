package account

import (
	"io"
	"net/url"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/domain/downloads"
)

func TestAttachmentOwnership(t *testing.T) {
	t.Setenv("ASSETS_DIR", t.TempDir()+"/assets")
	ctx := t.Context()
	c := newCenter(t)
	product := c.Product("Tee", "tee", "10")
	owner := c.signIn(t, "a@example.test")
	other := c.signIn(t, "b@example.test")
	placed := c.buy(t, owner.Session, "a@example.test", product, 1)
	guest := c.buy(t, "", "g@example.test", product, 1)
	body := "%PDF-1.4\nproof\n%%EOF"
	share := func(order string) downloads.Attachment {
		id, _ := strconv.ParseInt(order, 10, 64)
		f, e := downloads.SaveAttachment(ctx, c.native.DB, id, "merchant", downloads.AttachmentChange{Action: "upload", Key: uuid.New(), Body: []byte(body), Filename: "secret.pdf"})
		if e != nil {
			t.Fatal(e)
		}
		f, e = downloads.SaveAttachment(ctx, c.native.DB, id, "merchant", downloads.AttachmentChange{Action: "edit", Key: uuid.New(), ID: f.ID, Expected: 1, Name: "Proof", Visible: true})
		if e != nil {
			t.Fatal(e)
		}
		return f
	}
	a := share(placed.Order.ID)
	g := share(guest.Order.ID)
	check := func(session string, access AttachmentAccess, f downloads.Attachment, ok bool) {
		t.Helper()
		v := c.visit(session)
		info, stream, e := c.svc.Attachment(ctx, v, AttachmentFile{access, f.ID, f.Revision})
		var data []byte
		if e == nil {
			defer stream.Close()
			data, e = io.ReadAll(stream)
		}
		if ok {
			if e != nil || string(data) != body || info.Filename != "" || info.Actor != "" {
				t.Fatal(info, e)
			}
			list, e := c.svc.Attachments(ctx, v, access)
			if e != nil || len(list) != 1 || list[0] != info {
				t.Fatal(list, e)
			}
		} else if e == nil || len(data) != 0 {
			t.Fatal("unexpected access")
		}
	}
	access := AttachmentAccess{Order: placed.Order.ID, Email: "a@example.test"}
	check(owner.Session, access, a, true)
	check(other.Session, access, a, false)
	check("", access, a, false)
	check(owner.Session, access, g, false)
	u, _ := url.Parse(guest.Order.ReceivedURL)
	receipt := AttachmentAccess{Key: u.Query().Get("key")}
	check("", receipt, g, true)
	check("", receipt, a, false)
	c.Exec("UPDATE commerce.orders SET created_at=now()-interval '2 days'")
	check("", receipt, g, false)
	receipt.Email = "g@example.test"
	check("", receipt, g, true)
	receipt.Key += "x"
	check("", receipt, g, false)
}
