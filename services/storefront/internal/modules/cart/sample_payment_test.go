package cart

import (
	"testing"

	"tabcommerce.io/storefront/internal/storeapi"
)

func TestSamplePaymentScenarios(t *testing.T) {
	s := newShop(t)
	s.Gateways()
	s.Exec("UPDATE stores SET samples_installed=true, password_enabled=true, sample_payment=true")
	_, token := s.add(t, "", s.Product("Tee", "tee", "10"), 1)
	v := s.visit(token)
	form, err := s.svc.CheckoutForm(t.Context(), v)
	if err != nil {
		t.Fatal(err)
	}
	if len(form.PaymentMethods) != 1 || form.PaymentMethods[0].Component != "test" || !form.PaymentMethods[0].HasFields || form.PaymentMethods[0].Config["test_mode"] != true {
		t.Fatalf("sample form: %+v", form.PaymentMethods)
	}
	total := s.addressed(t, token).Cart.Total
	submit := func(data ...storeapi.KeyValue) string {
		_, _, err := s.svc.Submit(t.Context(), v, storeapi.SubmitInput{BillingAddress: home, ShippingAddress: home, PaymentMethod: "merqa_test", PaymentData: data, ExpectedTotal: total})
		return refused(err)
	}
	outcome := func(result string) storeapi.KeyValue {
		return storeapi.KeyValue{Key: "merqa_test_result", Value: result}
	}
	for _, tc := range []struct {
		data []storeapi.KeyValue
		want string
	}{
		{nil, "payment_failed"},
		{[]storeapi.KeyValue{outcome("4")}, "payment_failed"},
		{[]storeapi.KeyValue{outcome("1"), outcome("1")}, "payment_failed"},
		{[]storeapi.KeyValue{{Key: "merqa_test_card_number", Value: "1"}}, "payment_failed"},
		{[]storeapi.KeyValue{outcome("2")}, "payment_failed"},
		{[]storeapi.KeyValue{outcome("3")}, "checkout_unavailable"},
	} {
		if got := submit(tc.data...); got != tc.want {
			t.Fatalf("scenario %+v: got %q, want %q", tc.data, got, tc.want)
		}
		if s.Count("SELECT count(*) FROM commerce.orders") != 0 {
			t.Fatal("test failure placed an order")
		}
	}
	if got := submit(outcome("1")); got != "" || s.Count("SELECT count(*) FROM commerce.orders") != 1 {
		t.Fatalf("approval: %s", got)
	}
	s.Gateways("merqa_test")
	s.Exec("UPDATE stores SET password_enabled=false")
	form, err = s.svc.CheckoutForm(t.Context(), v)
	if err != nil || len(form.PaymentMethods) != 0 {
		t.Fatal("retired scan must not reactivate sample payments", err)
	}
}
