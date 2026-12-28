package account

import (
	"bytes"
	"net/url"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/downloads"
	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/storeapi"
)

func TestDigitalAcknowledgementAtCheckout(t *testing.T) {
	c := newCenter(t)
	ctx := t.Context()
	p := c.Product("Guide", "guide", "9")
	c.Exec("UPDATE commerce.products SET virtual=true WHERE id=$1", p)
	c.Exec("INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES ('aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa','guide.pdf',9,repeat('0',64))")
	c.Exec("INSERT INTO commerce.digital_product_offers(product_id,acknowledgement) VALUES($1,'I request immediate delivery.')", p)
	c.Exec("INSERT INTO commerce.digital_product_files(product_id,position,file_id) VALUES($1,1,'aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa')", p)
	v := cart.Visit{Host: "shop.test", Market: "us", Locale: "en_US"}
	_, token, err := c.cart.Cart(ctx, v, cart.Change{Add: p, Quantity: 1})
	if err != nil {
		t.Fatal(err)
	}
	v.Token = token
	home := map[string]any{"email": "reader@example.test", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}
	co, _, err := c.cart.UpdateCustomer(ctx, v, storeapi.CustomerInput{BillingAddress: home})
	if err != nil || !co.DigitalOnly || co.NeedsShipping || len(co.Acknowledgements) != 1 {
		t.Fatalf("digital checkout %+v %v", co, err)
	}
	input := storeapi.SubmitInput{BillingAddress: home, PaymentMethod: "bacs", ExpectedTotal: co.Cart.Total}
	if _, _, err = c.cart.Submit(ctx, v, input); err == nil {
		t.Fatal("missing consent accepted")
	}
	input.AcceptedAcknowledgements = []string{co.Acknowledgements[0].Proof}
	c.Exec("UPDATE commerce.digital_product_offers SET acknowledgement='Changed wording'")
	if _, _, err = c.cart.Submit(ctx, v, input); err == nil {
		t.Fatal("stale consent accepted")
	}
	co, _, err = c.cart.Checkout(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	input.AcceptedAcknowledgements = []string{co.Acknowledgements[0].Proof}
	if _, _, err = c.cart.Submit(ctx, v, input); err != nil {
		t.Fatal(err)
	}
	if c.Count("SELECT count(*) FROM commerce.download_grants WHERE accepted_text='Changed wording'") != 1 {
		t.Fatal("missing acceptance record")
	}
}

func TestSampleCheckoutReceiptDelivery(t *testing.T) {
	t.Setenv("ASSETS_DIR", t.TempDir()+"/assets")
	c := newCenter(t)
	ctx := t.Context()
	c.Gateways()
	c.Exec("UPDATE stores SET samples_installed=true,password_enabled=true,sample_payment=true")
	c.Exec(`UPDATE commerce.store_settings SET checkout_settings='{"checkout":{"registration_account":"no"}}'`)
	p := c.Product("Planner", "planner", "19")
	c.Exec("UPDATE commerce.products SET virtual=true WHERE id=$1", p)
	payload := []byte("%PDF-1.4\nPlanner\n%%EOF")
	file, err := downloads.Upload(ctx, c.DB, uuid.New(), "planner.pdf", bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	c.Exec("INSERT INTO commerce.digital_product_offers(product_id,max_downloads,lifetime_days) VALUES($1,2,3)", p)
	c.Exec("INSERT INTO commerce.digital_product_files(product_id,position,file_id) VALUES($1,1,$2::uuid)", p, file.ID)
	v := cart.Visit{Host: "shop.test", Market: "us", Locale: "en_US"}
	_, token, err := c.cart.Cart(ctx, v, cart.Change{Add: p, Quantity: 1})
	if err != nil {
		t.Fatal(err)
	}
	v.Token = token
	home := map[string]any{"email": "reader@example.test", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}
	co, _, err := c.cart.UpdateCustomer(ctx, v, storeapi.CustomerInput{BillingAddress: home})
	if err != nil || co.NeedsShipping {
		t.Fatalf("checkout: %v", err)
	}
	in := storeapi.SubmitInput{BillingAddress: home, PaymentMethod: "merqa_test", ExpectedTotal: co.Cart.Total, PaymentData: []storeapi.KeyValue{{Key: "merqa_test_result", Value: "2"}}}
	if _, _, err = c.cart.Submit(ctx, v, in); err == nil || c.Count("SELECT count(*) FROM commerce.download_grants") != 0 {
		t.Fatal("decline must not deliver")
	}
	in.PaymentData[0].Value = "1"
	placed, _, err := c.cart.Submit(ctx, v, in)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := url.Parse(placed.Order.ReceivedURL)
	if err != nil {
		t.Fatal(err)
	}
	buyer := c.visit("")
	files, err := c.svc.Downloads(ctx, buyer, DownloadRequest{Key: receipt.Query().Get("key")})
	if err != nil || len(files) != 1 || files[0].Status != "ready" || files[0].Proof == "" {
		t.Fatalf("missing receipt download: %v", err)
	}
	f := files[0]
	open := func() (*downloads.Transfer, error) {
		return c.svc.OpenDownload(ctx, buyer, f.ID, f.Proof, uuid.NewString())
	}
	for range 2 {
		stream, err := open()
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if _, err = stream.WriteTo(&out); err != nil || !bytes.Equal(payload, out.Bytes()) {
			t.Fatalf("download: %v", err)
		}
	}
	if _, err = open(); err == nil {
		t.Fatal("previous proof bypassed the usage limit")
	}
}
