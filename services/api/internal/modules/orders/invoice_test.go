package orders

import (
	"testing"

	"github.com/google/uuid"
)

func TestInvoiceOperationsUseNativeCheckout(t *testing.T) {
	s := newShop(t)
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: 1})
	var key string
	s.scan("SELECT order_key FROM commerce.orders WHERE id=$1", []any{id}, &key)
	check := func(id int64, send bool, link string) {
		t.Helper()
		out, err := s.svc.Operations(t.Context(), s.actor.StoreID, id)
		if err != nil || out.CanSendInvoice != send || out.PaymentURL != link {
			t.Fatalf("can send = %v, link matches = %v, err = %v", out.CanSendInvoice, out.PaymentURL == link, err)
		}
	}
	check(id, false, "")
	s.exec("INSERT INTO domains(host,kind,is_primary) VALUES('shop.example.test','custom',true)")
	check(id, false, "")
	s.exec(`UPDATE commerce.store_settings SET checkout_settings='{"payments":{"cod.enabled":"yes"}}'`)
	want := "https://shop.example.test/checkouts/pay?key=" + key
	check(id, true, want)
	s.exec("UPDATE commerce.orders SET payment_method='merqa_stripe' WHERE id=$1", id)
	check(id, false, "")
	s.exec("UPDATE commerce.orders SET payment_method='' WHERE id=$1", id)
	s.exec("UPDATE commerce.orders SET customer_id=NULL,billing_address='{}' WHERE id=$1", id)
	check(id, false, "")
	s.exec(`UPDATE commerce.orders SET billing_address='{"email":"ada@example.test"}' WHERE id=$1`, id)
	s.exec("INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES ('aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa','guide.pdf',9,repeat('0',64))")
	s.exec("INSERT INTO commerce.digital_product_offers(product_id) VALUES($1)", s.ebook)
	s.exec("INSERT INTO commerce.digital_product_files(product_id,position,file_id) VALUES($1,1,'aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa')", s.ebook)
	digital := s.place(ManualLine{ProductID: s.ebook, Quantity: 1})
	check(digital, false, "")
	draft, err := s.svc.SaveManual(t.Context(), s.actor, ManualInput{Key: uuid.NewString(), Order: ManualOrder{Status: "checkout-draft", Billing: german, Shipping: german, LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}}}})
	if err != nil || draft.Status != "saved" {
		t.Fatal(err, draft.Status)
	}
	check(draft.ID, true, "")
	s.exec("UPDATE commerce.orders SET source='storefront' WHERE id=$1", draft.ID)
	check(draft.ID, false, "")
	s.exec("UPDATE commerce.orders SET order_state='failed' WHERE id=$1", id)
	check(id, true, want)
	s.exec("UPDATE commerce.orders SET order_state='cancelled' WHERE id=$1", id)
	check(id, false, "")
	s.exec("UPDATE commerce.orders SET order_state='pending',funds_state='paid' WHERE id=$1", id)
	check(id, false, "")
	s.exec("UPDATE commerce.orders SET funds_state='unpaid',order_key='broken?key' WHERE id=$1", id)
	check(id, false, "")
	s.exec("UPDATE commerce.orders SET order_key=$2 WHERE id=$1", id, key)
	s.exec("UPDATE domains SET host='user@evil.test'")
	check(id, false, "")
}
