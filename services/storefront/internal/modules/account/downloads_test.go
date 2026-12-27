package account

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestDigitalOrderLifecycle(t *testing.T) {
	c := newCenter(t)
	product := c.Product("Guide", "guide", "9")
	c.Exec("UPDATE commerce.products SET virtual=true WHERE id=$1", product)
	c.Exec("INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES ('aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa','guide.pdf',9,repeat('0',64))")
	c.Exec("INSERT INTO commerce.digital_product_offers(product_id) VALUES($1)", product)
	c.Exec("INSERT INTO commerce.digital_product_files(product_id,position,file_id) VALUES($1,1,'aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa')", product)
	buyer := c.signIn(t, "reader@example.test")
	c.buy(t, buyer.Session, "reader@example.test", product, 1)
	if c.Count("SELECT sum(quantity) FROM commerce.order_lines") != 1 {
		t.Fatal("expected one purchased unit")
	}
	if c.Count("SELECT count(*) FROM commerce.download_grants") != 1 {
		t.Fatal("missing frozen order line")
	}
	if c.Count("SELECT count(*) FROM commerce.download_access WHERE available") != 0 {
		t.Fatal("unpaid access")
	}
	c.Exec("UPDATE commerce.orders SET funds_state='paid',paid_at=now(),order_state='processing'")
	c.Exec("UPDATE commerce.orders SET funds_state='paid'")
	c.Exec("DELETE FROM commerce.digital_product_offers")
	if c.Count("SELECT count(*) FROM commerce.download_access WHERE available AND customer_id=$1", buyer.Customer.ID) != 1 {
		t.Fatal("paid access")
	}
	c.Exec("UPDATE commerce.orders SET fulfillment_holds=ARRAY['dispute']")
	if c.Count("SELECT count(*) FROM commerce.download_access WHERE available") != 0 {
		t.Fatal("disputed")
	}
	c.Exec("UPDATE commerce.orders SET fulfillment_holds='{}',funds_state='partially_refunded'")
	c.Exec(`WITH r AS (INSERT INTO commerce.order_refunds(order_id,amount) SELECT id,total_amount FROM commerce.orders RETURNING id,order_id)
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax)
 SELECT l.order_id,r.id,l.id,l.quantity,l.total_net,l.total_tax FROM commerce.order_lines l JOIN r ON r.order_id=l.order_id`)
	if c.Count("SELECT count(*) FROM commerce.download_access WHERE available") != 0 {
		t.Fatal("refunded line")
	}
	c.Exec("UPDATE commerce.orders SET funds_state='refunded'")
	if c.Count("SELECT count(*) FROM commerce.download_access WHERE available") != 0 {
		t.Fatal("refunded order")
	}
}

func TestDigitalRecoveryWithoutRegistration(t *testing.T) {
	ctx := t.Context()
	c := newCenter(t)
	c.Exec(`UPDATE commerce.store_settings SET checkout_settings='{"checkout":{"registration_account":"no"}}'`)
	p := c.Product("Book", "book", "10")
	c.Exec("INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES ('aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa','guide.pdf',9,repeat('0',64))")
	c.Exec("INSERT INTO commerce.digital_product_offers(product_id) VALUES($1)", p)
	c.Exec("INSERT INTO commerce.digital_product_files(product_id,position,file_id) VALUES($1,1,'aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa')", p)
	c.buy(t, "", "buyer@example.test", p, 1)
	c.Exec("UPDATE commerce.orders SET funds_state='paid',paid_at=now(),order_state='processing'")
	v := c.visit("")
	for _, email := range []string{"nobody@example.test", "buyer@example.test"} {
		if err := c.svc.SendDownloadCode(ctx, v, email); err != nil {
			t.Fatal(err)
		}
	}
	if len(c.codes) != 1 {
		t.Fatal("sent to nonbuyer")
	}
	found, err := c.svc.Downloads(ctx, v, DownloadRequest{Email: "buyer@example.test", Code: c.codes["buyer@example.test"]})
	if err != nil || len(found) != 1 || found[0].Proof == "" {
		t.Fatalf("recovery %v %v", found, err)
	}
	if _, err := c.svc.OpenDownload(ctx, v, found[0].ID, "invalid", ""); err == nil {
		t.Fatal("invalid proof")
	}
	c.native.Now = func() time.Time { return time.Now().Add(16 * time.Minute) }
	if _, err := c.svc.OpenDownload(ctx, v, found[0].ID, found[0].Proof, uuid.NewString()); err == nil {
		t.Fatal("expired proof")
	}
	c.native.Now = nil
	if _, err = c.svc.Downloads(ctx, v, DownloadRequest{Email: "buyer@example.test", Code: c.codes["buyer@example.test"]}); err == nil {
		t.Fatal("code replay")
	}
}
