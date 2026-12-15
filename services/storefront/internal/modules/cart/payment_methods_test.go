package cart

import (
	"encoding/json"
	"strings"
	"testing"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

// payments saves Settings › Payments as Admin writes it: one flat group of "<method>.<field>" values.
func payments(s nativefixture.Store, values string) {
	s.T.Helper()
	s.Exec(`UPDATE commerce.store_settings SET checkout_settings = jsonb_set(checkout_settings, '{payments}', $1::jsonb)`, values)
}

// N-5: a method the merchant turns on in Settings › Payments is offered at checkout and can place an order.
func TestCheckoutOffersTheOfflineMethodsOfPaymentSettings(t *testing.T) {
	db := pgtest.Pool(t)
	s := shop{Store: nativefixture.New(t, db)}
	s.Markets(nativefixture.USMarket)
	s.FlatShipping("us", "Standard", "5")
	s.svc = service(db, s.ID, 0)
	tee := s.Product("Tee", "tee", "10")
	payments(s.Store, `{"cod.enabled":"yes","cod.title":"Pay the courier","cod.description":"Cash only.","bacs.enabled":"no","bacs.title":"Bank transfer","cheque.enabled":"yes","cheque.title":""}`)

	form, err := s.svc.CheckoutForm(t.Context(), s.visit(""))
	if err != nil {
		t.Fatal(err)
	}
	// Admin's order is bank transfer, cash on delivery, cheque; a blank title falls back to the method's name.
	if got := form.PaymentMethods; len(got) != 2 || got[0].ID != "cod" || got[0].Title != "Pay the courier" || got[0].Description != "Cash only." ||
		got[1].ID != "cheque" || got[1].Title != "Check payments" {
		t.Fatalf("payment methods: %+v", got)
	}
	_, token := s.add(t, "", tee, 1)
	checkout := s.addressed(t, token)
	if got := checkout.PaymentMethods; len(got) != 2 || got[0] != "cod" || got[1] != "cheque" {
		t.Fatalf("checkout methods: %+v", got)
	}
	if _, err := s.submit(t, s.visit(token), checkout.Cart.Total, "bacs"); refused(err) != "payment_method_unavailable" {
		t.Fatalf("disabled method: %v", err)
	}
	if out, err := s.submit(t, s.visit(token), checkout.Cart.Total, "cod"); err != nil || out == nil {
		t.Fatalf("cash on delivery order: %+v %v", out, err)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.orders WHERE payment_method = 'cod' AND payment_method_title = 'Pay the courier'`); n != 1 {
		t.Fatalf("orders paid on delivery: %d", n)
	}
}

// N-5: payment_methods is an array in every answer, also when the store takes no payment at all.
func TestPaymentMethodsAreAlwaysAnArray(t *testing.T) {
	db := pgtest.Pool(t)
	s := shop{Store: nativefixture.New(t, db)}
	s.Markets(nativefixture.USMarket)
	s.FlatShipping("us", "Standard", "5")
	s.svc = service(db, s.ID, 0)
	tee := s.Product("Tee", "tee", "10")
	for _, settings := range []string{`{}`, `{"cod.enabled":"no"}`, `"broken"`} {
		payments(s.Store, settings)
		form, err := s.svc.CheckoutForm(t.Context(), s.visit(""))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(form)
		if err != nil || form.PaymentMethods == nil || !strings.Contains(string(raw), `"payment_methods":[]`) {
			t.Fatalf("%s: form %s %v", settings, raw, err)
		}
		_, token := s.add(t, "", tee, 1)
		checkout, _, err := s.svc.Checkout(t.Context(), s.visit(token))
		if err != nil {
			t.Fatal(err)
		}
		if raw, err = json.Marshal(checkout); err != nil || !strings.Contains(string(raw), `"payment_methods":[]`) {
			t.Fatalf("%s: checkout %s %v", settings, raw, err)
		}
	}
}

// s6 regression follow-up: a German checkout offered "Cash on delivery" and the order pages and mail
// kept it. A built-in method the merchant gave no title is offered in the shopper's language, while
// the order keeps the method's English default so each page names it in its own language.
func TestBuiltInPaymentTitlesFollowTheShopperLanguage(t *testing.T) {
	s := newShop(t)
	s.Markets(`[{"id":"de","primary":true,"countries":["DE"],"currency":"EUR","currency_decimals":2,"rate":"1","rounding":"none","languages":["de_DE","zh_CN"]}]`)
	payments(s.Store, `{"cod.enabled":"yes","cod.title":"","cheque.enabled":"yes","cheque.title":"Scheck an uns senden"}`)
	for _, c := range []struct{ locale, cod, bacs string }{{"de_DE", "Nachnahme", "Direkte Banküberweisung"}, {"zh_CN", "货到付款", "银行转账"}} {
		form, err := s.svc.CheckoutForm(t.Context(), Visit{Host: "shop.test", Market: "de", Locale: c.locale})
		if err != nil {
			t.Fatal(err)
		}
		titles := map[string]string{}
		for _, m := range form.PaymentMethods {
			titles[m.ID] = m.Title
		}
		// The fixture's gateway scan also lists bank transfer, untitled.
		if titles["cod"] != c.cod || titles["bacs"] != c.bacs || titles["cheque"] != "Scheck an uns senden" {
			t.Errorf("%s: payment methods %v", c.locale, titles)
		}
	}
	if offline["cod"] != "Cash on delivery" {
		t.Errorf("an order keeps the English default, got %q", offline["cod"])
	}
}
