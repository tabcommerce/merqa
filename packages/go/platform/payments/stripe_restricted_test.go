package payments

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestStripeRestrictedBindsCredentialToOriginalAccount(t *testing.T) {
	a := stripeAttempt()
	account, status, requests := a.Account, http.StatusOK, 0
	transport := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer rk_test_example" || r.Header.Get("Stripe-Account") != "" || r.Header.Get("Stripe-Version") != "2026-09-30.endive" {
			t.Error("unexpected direct account credentials or API version")
		}
		switch r.URL.RequestURI() {
		case "/v1/account":
			w.WriteHeader(status)
			fmt.Fprintf(w, `{"object":"account","id":%q}`, account)
		case "/v1/payment_intents/pi_A":
			w.WriteHeader(http.StatusForbidden)
		default:
			t.Error("unexpected operation")
		}
	})
	for _, key := range []string{"sk_test_example", "rk_live_example", "rk_test_"} {
		if s, err := NewStripeRestricted(t.Context(), a.Merchant, key, transport); s != nil || !errors.Is(err, ErrInvalid) || requests != 0 {
			t.Fatalf("wrong key type or mode reached provider: %v", err)
		}
	}
	s, err := NewStripeRestricted(t.Context(), a.Merchant, "rk_test_example", transport)
	if err != nil || requests != 1 {
		t.Fatalf("account validation: %v", err)
	}
	if _, err := s.Lookup(t.Context(), a, "pi_A"); !errors.Is(err, ErrUnauthorized) || requests != 2 {
		t.Fatalf("original account lookup: %v", err)
	}
	account = "acct_B"
	if s, err := NewStripeRestricted(t.Context(), a.Merchant, "rk_test_example", transport); s != nil || !errors.Is(err, ErrMismatch) {
		t.Fatalf("other merchant: %v", err)
	}
	status = http.StatusForbidden
	if s, err := NewStripeRestricted(t.Context(), a.Merchant, "rk_test_example", transport); s != nil || !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked key: %v", err)
	}
}
