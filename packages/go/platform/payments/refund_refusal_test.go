package payments

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"
)

// errDeferred marks table rows that expect a Deferred, whatever its wait.
var errDeferred = errors.New("deferred")

// Only the provider's own decoded refusal of POST /v1/refunds says that no
// refund was created and none will be. Its decoded rate limit says the request
// was not processed and may be sent again after a wait. Everything else after
// the fence stays unknown.
func TestStripeRefundRefusalIsNotAnUnknownOutcome(t *testing.T) {
	a := stripeAttempt()
	claim := RefundClaim{Payment: "pi_A", Command: "refund-1", Amount: Money{Minor: 544, Currency: "USD"}}
	pi := cardIntent(a, "succeeded")
	pi["amount_received"] = 1088
	pi["latest_charge"] = map[string]any{"object": "charge", "id": "ch_A", "status": "succeeded", "captured": true, "amount_captured": 1088, "currency": "usd", "amount_refunded": 0, "disputed": false, "payment_intent": "pi_A", "livemode": false}
	for name, c := range map[string]struct {
		status int
		body   string
		want   error
		header string // Stripe-Rate-Limited-Reason
		after  string // Retry-After
		wait   time.Duration
	}{
		"invalid request":      {status: 400, body: `{"error":{"type":"invalid_request_error","code":"charge_already_refunded"}}`, want: ErrRefused},
		"insufficient balance": {status: 400, body: `{"error":{"type":"invalid_request_error","code":"balance_insufficient"}}`, want: ErrRefused},
		"request failed":       {status: 402, body: `{"error":{"type":"card_error"}}`, want: ErrRefused},
		// A limit is temporary: the request was not processed and may be sent again.
		"rate limited":            {status: 429, body: `{"error":{"type":"invalid_request_error","code":"rate_limit"}}`, want: errDeferred, after: "7", wait: 7 * time.Second},
		"rate limited by header":  {status: 429, body: `{"error":{"type":"invalid_request_error"}}`, want: errDeferred, header: "endpoint-rate"},
		"object locked":           {status: 429, body: `{"error":{"type":"invalid_request_error","code":"lock_timeout"}}`, want: errDeferred},
		"asked to wait for days":  {status: 429, body: `{"error":{"code":"rate_limit"}}`, want: errDeferred, after: "999999", wait: 24 * time.Hour},
		"unreadable wait":         {status: 429, body: `{"error":{"code":"rate_limit"}}`, want: errDeferred, after: "soon"},
		"key replayed":            {status: 400, body: `{"error":{"type":"idempotency_error"}}`, want: ErrUnknown},
		"key in use":              {status: 409, body: `{"error":{"type":"idempotency_error","code":"idempotency_key_in_use"}}`, want: ErrUnknown},
		"provider fault":          {status: 500, body: `{"error":{"type":"api_error"}}`, want: ErrUnknown},
		"edge answer":             {status: 400, body: `<html>Bad Request</html>`, want: ErrUnknown},
		"unexplained 429":         {status: 429, body: `{}`, want: ErrUnknown, after: "7"},
		"edge 429":                {status: 429, body: `<html>Too Many Requests</html>`, want: ErrUnknown, header: "global-rate"},
		"credential rejected":     {status: 401, body: `{"error":{"type":"invalid_request_error"}}`, want: ErrUnauthorized},
		"account not reachable":   {status: 403, body: `{"error":{"type":"invalid_request_error"}}`, want: ErrUnauthorized},
		"gateway without a body":  {status: 502, body: ``, want: ErrUnknown},
		"refusal on another type": {status: 404, body: `{"error":{"type":"api_connection_error"}}`, want: ErrUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			writes, fenced := 0, 0
			s := testStripe(a.Merchant, fixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/payment_intents/pi_A":
					json.NewEncoder(w).Encode(pi)
				case "POST /v1/refunds":
					writes++
					if c.header != "" {
						w.Header().Set("Stripe-Rate-Limited-Reason", c.header)
					}
					if c.after != "" {
						w.Header().Set("Retry-After", c.after)
					}
					w.WriteHeader(c.status)
					w.Write([]byte(c.body))
				default:
					t.Error("unexpected request")
					w.WriteHeader(500)
				}
			}))
			ref, err := s.Refund(context.Background(), a, claim, func() error { fenced++; return nil })
			var deferred Deferred
			if c.want == errDeferred {
				// To every caller that does not handle it, a deferral is an unknown outcome.
				if ref != "" || !errors.As(err, &deferred) || deferred.After != c.wait || !errors.Is(err, ErrUnknown) || errors.Is(err, ErrRefused) || writes != 1 || fenced != 1 {
					t.Fatalf("ref=%q err=%v wait=%s writes=%d fenced=%d", ref, err, deferred.After, writes, fenced)
				}
				return
			}
			if ref != "" || !errors.Is(err, c.want) || errors.Is(err, ErrRefused) != (c.want == ErrRefused) || errors.As(err, &deferred) || writes != 1 || fenced != 1 {
				t.Fatalf("ref=%q err=%v writes=%d fenced=%d", ref, err, writes, fenced)
			}
		})
	}
	// A read is never a refusal: the same answers to a lookup stay unknown.
	s := testStripe(a.Merchant, fixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		w.Write([]byte(`{"error":{"type":"invalid_request_error","code":"resource_missing"}}`))
	}))
	if _, err := s.LookupRefund(context.Background(), a, claim, "re_A"); !errors.Is(err, ErrUnknown) || errors.Is(err, ErrRefused) {
		t.Fatalf("lookup: %v", err)
	}
}

// resentKeys checks what three refund sends carried: a rate-limited send, the
// send that repeats it after the wait, and a send for another command. The
// first is compared with a literal: a stored intent is sent again by a later
// process, perhaps a later build, so the derivation itself must not move.
func resentKeys(t *testing.T, what string, keys []string, first string) {
	t.Helper()
	if len(keys) != 3 || keys[0] != first || keys[1] != keys[0] || keys[2] == "" || keys[2] == keys[0] {
		t.Fatalf("%s across a resend and another command: %q, want %q first", what, keys, first)
	}
}

// A rate limit hands the same request back. The send after the wait must carry
// the key of the send Stripe did not process: were the first one processed
// after all, a new key would make a second refund.
func TestStripeRefundIsSentAgainUnderItsFirstKey(t *testing.T) {
	a := stripeAttempt()
	claim := RefundClaim{Payment: "pi_A", Command: "refund-1", Amount: Money{Minor: 544, Currency: "USD"}}
	pi := cardIntent(a, "succeeded")
	pi["amount_received"] = 1088
	pi["latest_charge"] = map[string]any{"object": "charge", "id": "ch_A", "status": "succeeded", "captured": true, "amount_captured": 1088, "currency": "usd", "amount_refunded": 0, "disputed": false, "payment_intent": "pi_A", "livemode": false}
	var headers, marks []string
	transport := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/payment_intents/pi_A":
			json.NewEncoder(w).Encode(pi)
		case "POST /v1/refunds":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			mark := r.PostForm.Get("metadata[merqa_refund]")
			headers, marks = append(headers, r.Header.Get("Idempotency-Key")), append(marks, mark)
			if len(headers) == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(429)
				w.Write([]byte(`{"error":{"type":"invalid_request_error","code":"rate_limit"}}`))
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"id": "re_A", "object": "refund", "charge": "ch_A", "payment_intent": "pi_A", "metadata": map[string]string{"merqa_refund": mark}, "amount": 544, "currency": "usd", "status": "pending"})
		default:
			t.Error("unexpected request")
			w.WriteHeader(500)
		}
	})
	ctx := context.Background()
	if _, err := testStripe(a.Merchant, transport).Refund(ctx, a, claim, allowRefund); !errors.As(err, new(Deferred)) {
		t.Fatalf("rate-limited send: %v", err)
	}
	// The send after the wait belongs to a later turn, with its own client.
	s := testStripe(a.Merchant, transport)
	if ref, err := s.Refund(ctx, a, claim, allowRefund); err != nil || ref != "re_A" {
		t.Fatalf("send after the wait: %q %v", ref, err)
	}
	other := claim
	other.Command = "refund-2"
	if _, err := s.Refund(ctx, a, other, allowRefund); err != nil {
		t.Fatalf("another command: %v", err)
	}
	const key = "ad6c53a85a570e2ca0af6857eb3f3657d4280ac10dbd232f0c477899977ccc3a"
	resentKeys(t, "Idempotency-Key", headers, key)
	resentKeys(t, "refund metadata", marks, key)
}
