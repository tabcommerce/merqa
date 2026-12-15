package payments

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func allowRefund() error { return nil }

// Exercise real HTTP, remapping only the provider's fixed HTTPS origin.
func fixture(t *testing.T, handler http.HandlerFunc) http.RoundTripper {
	return fixtureAt(t, "api.stripe.com", handler)
}

func fixtureAt(t *testing.T, host string, handler http.HandlerFunc) http.RoundTripper {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	target, _ := url.Parse(server.URL)
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme != "https" || req.URL.Host != host {
			t.Errorf("unexpected outbound origin %s", req.URL.Host)
			return nil, errors.New("unexpected origin")
		}
		r := req.Clone(req.Context())
		r.URL.Host = target.Host
		return server.Client().Transport.RoundTrip(r)
	})
}

func stripeAttempt() Attempt {
	return Attempt{Merchant: Merchant{Store: "store-A", Source: "woo-A", Provider: "stripe", Mode: "test", Account: "acct_A", Generation: 3}, Checkout: "purchase-A", Revision: 2, Number: 1, Amount: Money{Minor: 1088, Currency: "USD"}}
}

func testStripe(m Merchant, transport http.RoundTripper) *Stripe {
	return &Stripe{merchant: m, auth: http.Header{"Authorization": {"Bearer test-key"}}, transport: transport}
}

func TestOutboundOperationPolicy(t *testing.T) {
	a := stripeAttempt()
	calls := 0
	stripe := testStripe(a.Merchant, fixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Redirect(w, r, "https://other.invalid/", 307)
	}))
	for _, ref := range []string{"", "pi_other/cancel", "pi_A?expand=customer", "../refunds", "https://other.invalid/"} {
		if _, err := stripe.Lookup(context.Background(), a, ref); !errors.Is(err, ErrInvalid) {
			t.Fatalf("ref %q: %v", ref, err)
		}
	}
	for _, alter := range []func(*Attempt){func(a *Attempt) { a.Store = "other" }, func(a *Attempt) { a.Generation++ }, func(a *Attempt) { a.Mode = "live" }, func(a *Attempt) { a.Account = "acct_B" }, func(a *Attempt) { a.Amount.Minor = 0 }} {
		b := a
		alter(&b)
		if _, err := stripe.Create(context.Background(), b, "cmd-1"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("foreign/invalid attempt: %v", err)
		}
	}
	if calls != 0 {
		t.Fatalf("rejected input sent %d requests", calls)
	}
	// Stripe expects 500 for five ISK. Never transmit an unchecked ISO minor
	// amount as provider units for a currency outside the supported table.
	otherCurrency := a
	otherCurrency.Amount = Money{Minor: 5, Currency: "ISK"}
	if _, err := stripe.Create(context.Background(), otherCurrency, "cmd-isk"); !errors.Is(err, ErrInvalid) || calls != 0 {
		t.Fatalf("unmapped charge units: %v requests=%d", err, calls)
	}
	if _, err := stripe.Create(context.Background(), a, "cmd-1"); !errors.Is(err, ErrUnknown) || calls != 1 {
		t.Fatalf("redirect: %v requests=%d", err, calls)
	}
}

func TestStripeRecoverOriginalIntent(t *testing.T) {
	a := stripeAttempt()
	var meta string
	var wrong bool
	writes := 0
	stripe := testStripe(a.Merchant, fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Error("wrong credential scope")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/payment_intents":
			writes++
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			meta = r.PostForm.Get("metadata[merqa_attempt]")
			if meta == "" || r.PostForm.Get("amount") != "1088" || r.PostForm.Get("currency") != "usd" || r.PostForm.Get("confirmation_method") != "manual" || r.PostForm.Get("capture_method") != "automatic" || len(r.PostForm["allowed_payment_method_types[]"]) != 1 || r.PostForm.Get("allowed_payment_method_types[]") != "card" || len(r.PostForm) != 6 || r.Header.Get("Idempotency-Key") == "" {
				t.Error("unexpected create fields")
			}
			w.WriteHeader(503)
		case "GET /v1/payment_intents/search":
			if r.URL.Query().Get("query") != "metadata['merqa_attempt']:'"+meta+"'" {
				t.Error("unbound search")
			}
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "pi_1"}}, "has_more": false})
		case "GET /v1/payment_intents/pi_1":
			received := 1088
			if wrong {
				received = 1087
			}
			pi := cardIntent(a, "succeeded")
			pi["id"] = "pi_1"
			pi["amount_received"] = received
			pi["metadata"] = map[string]string{"merqa_attempt": meta}
			json.NewEncoder(w).Encode(pi)
		default:
			t.Error("unexpected operation")
			w.WriteHeader(404)
		}
	}))
	ctx := context.Background()
	if _, err := stripe.Create(ctx, a, "create-1"); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	got, err := stripe.Recover(ctx, a)
	if err != nil || got.State != Captured || got.Reference != "pi_1" || got.Amount != a.Amount || writes != 1 {
		t.Fatalf("recovery: %+v %v writes=%d", got, err, writes)
	}
	wrong = true
	if _, err = stripe.Lookup(ctx, a, "pi_1"); !errors.Is(err, ErrMismatch) {
		t.Fatalf("partial receipt passed: %v", err)
	}
}
