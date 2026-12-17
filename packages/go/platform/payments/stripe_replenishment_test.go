package payments

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestStripeRecurringRequiresBoundCustomerAndFinalAdmission(t *testing.T) {
	a := stripeAttempt()
	for _, tc := range []struct {
		name, customer string
		allowed        bool
		want           error
	}{
		{"admitted", "cus_A", true, nil},
		{"cancel first", "cus_A", false, ErrInvalid},
		{"substitution", "cus_B", true, ErrMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			admitted, sent := false, false
			stripe := testStripe(a.Merchant, fixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					if !admitted || r.PostFormValue("off_session") != "true" || r.PostFormValue("payment_method") != "pm_A" || r.URL.Path != "/v1/payment_intents/pi_A/confirm" {
						t.Error("unsafe confirmation")
					}
					sent = true
				}
				if r.URL.Path == "/v1/payment_methods/pm_A" {
					fmt.Fprint(w, `{"id":"pm_A","type":"card","customer":"cus_A","object":"payment_method","livemode":false}`)
					return
				}
				fmt.Fprintf(w, `{"id":"pi_A","object":"payment_intent","status":"requires_payment_method","livemode":false,"amount":1088,"amount_received":0,"currency":"usd","payment_method_types":["card"],"confirmation_method":"manual","capture_method":"automatic","customer":%q,"metadata":{"merqa_attempt":%q}}`, tc.customer, a.binding())
			}))
			err := stripe.ConfirmRecurring(t.Context(), a, "pi_A", "cmd", "cus_A", "pm_A", true, func() error {
				if !tc.allowed {
					return ErrInvalid
				}
				admitted = true
				return nil
			})
			if !errors.Is(err, tc.want) || sent != (tc.want == nil) {
				t.Fatal(err, sent)
			}
		})
	}
	live := a
	live.Mode = "live"
	s := testStripe(live.Merchant, roundTripFunc(func(*http.Request) (*http.Response, error) { t.Fatal("live network request"); return nil, nil }))
	if _, err := s.CreateRecurring(t.Context(), live, "cmd", "cus_A", true); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestStripeRecurringCapabilityReturnsOnlyResourceNames(t *testing.T) {
	a := stripeAttempt()
	s := testStripe(a.Merchant, fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Fatal("write during permission check")
		}
		switch r.URL.Path {
		case "/v1/setup_intents":
			http.Error(w, "fixture", 403)
		case "/v1/payment_methods/pm_card_visa":
			fmt.Fprint(w, `{"object":"payment_method"}`)
		default:
			fmt.Fprint(w, `{"object":"list"}`)
		}
	}))
	got, err := s.MissingRecurringReads(t.Context())
	if err != nil || len(got) != 1 || got[0] != "setup_intents" {
		t.Fatal(got, err)
	}
}

func TestStripeRecurringOriginalAuthentication(t *testing.T) {
	a := stripeAttempt()
	sent := 0
	stripe := testStripe(a.Merchant, fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if r.URL.Path != "/v1/payment_intents/pi_A/confirm" || r.PostFormValue("payment_method") != "pm_A" || r.PostFormValue("off_session") != "" || r.PostFormValue("use_stripe_sdk") != "true" {
				t.Error("not an interactive continuation")
			}
			sent++
		}
		fmt.Fprintf(w, `{"id":"pi_A","object":"payment_intent","status":"requires_payment_method","livemode":false,"amount":1088,"amount_received":0,"currency":"usd","payment_method_types":["card"],"confirmation_method":"manual","capture_method":"automatic","customer":"cus_A","metadata":{"merqa_attempt":%q},"last_payment_error":{"code":"authentication_required","payment_method":{"id":"pm_A"}}}`, a.binding())
	}))
	obs, method, err := stripe.LookupRecurring(t.Context(), a, "pi_A", "cus_A", "pm_A", true)
	if err != nil || method != "pm_A" || obs.State != AuthenticationRefused {
		t.Fatal(err, obs, method)
	}
	if err := stripe.ContinueRecurring(t.Context(), a, "pi_A", "cmd", "cus_A", "pm_B", true, func() error { return nil }); err == nil {
		t.Fatal("foreign card accepted")
	}
	if err := stripe.ContinueRecurring(t.Context(), a, "pi_A", "cmd", "cus_A", "pm_A", true, func() error { return ErrInvalid }); err == nil {
		t.Fatal("cancelled contract confirmed")
	}
	if err := stripe.ContinueRecurring(t.Context(), a, "pi_A", "cmd", "cus_A", "pm_A", true, func() error { return nil }); err != nil || sent != 1 {
		t.Fatal(err, sent)
	}
}

func TestStripeRecurringReplacementRequiresSameCustomer(t *testing.T) {
	for _, customer := range []string{"cus_A", "cus_B"} {
		s := testStripe(stripeAttempt().Merchant, fixture(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/setup_intents", "/v1/setup_intents/seti_A":
				fmt.Fprint(w, `{"id":"seti_A","object":"setup_intent","customer":"cus_A","payment_method":"pm_B","usage":"off_session","status":"succeeded","livemode":false}`)
			case "/v1/payment_methods/pm_B":
				fmt.Fprintf(w, `{"id":"pm_B","object":"payment_method","type":"card","customer":%q,"livemode":false}`, customer)
			default:
				t.Errorf("unexpected call %s", r.URL.Path)
			}
		}))
		setup, method, err := s.ReplaceTestCard(t.Context(), "cmd", "cus_A", "pm_B")
		if customer == "cus_A" && (err != nil || setup != "seti_A" || method != "pm_B") || customer == "cus_B" && (!errors.Is(err, ErrMismatch) || method != "") {
			t.Fatal(customer, err)
		}
	}
}
