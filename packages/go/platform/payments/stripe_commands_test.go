package payments

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

func cardIntent(a Attempt, status string) map[string]any {
	return map[string]any{"id": "pi_A", "object": "payment_intent", "livemode": false, "currency": "usd", "amount": 1088, "amount_received": 0, "status": status, "metadata": map[string]string{"merqa_attempt": a.binding()}, "confirmation_method": "manual", "capture_method": "automatic", "payment_method_types": []string{"card"}}
}

func TestStripeCardConfirmationAndCancellation(t *testing.T) {
	a := stripeAttempt()
	ctx := context.Background()
	pi := cardIntent(a, "requires_payment_method")
	writes := 0
	var keys []string
	s := testStripe(a.Merchant, fixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/payment_intents/pi_A":
		case "POST /v1/payment_intents/pi_A/confirm":
			writes++
			key := r.Header.Get("Idempotency-Key")
			if key == "" {
				t.Error("missing key")
			}
			keys = append(keys, key)
			if err := r.ParseForm(); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			if r.PostForm.Get("use_stripe_sdk") != "true" {
				t.Error("missing SDK confirmation")
			}
			if pi["status"] == "requires_payment_method" {
				if r.PostForm.Get("payment_method") != "pm_A" || len(r.PostForm) != 2 {
					t.Error("wrong initial parameters")
				}
				pi["status"] = "requires_action"
				pi["payment_method"] = "pm_A"
				pi["next_action"] = map[string]string{"type": "use_stripe_sdk"}
				pi["client_secret"] = "pi_A_secret_example"
			} else {
				if r.PostForm.Get("payment_method") != "pm_A" || len(r.PostForm) != 2 {
					t.Error("reconfirmation POST did not bind the originally admitted method")
				}
				pi["status"] = "succeeded"
				pi["amount_received"] = 1088
				w.WriteHeader(503)
				return
			}
		case "POST /v1/payment_intents/pi_A/cancel":
			writes++
			pi["status"] = "canceled"
		default:
			t.Error("unexpected request")
			w.WriteHeader(400)
			return
		}
		json.NewEncoder(w).Encode(pi)
	}))
	if err := s.Confirm(ctx, a, "pi_A", "initial", "pm_A"); err != nil {
		t.Fatal(err)
	}
	if err := s.Reconfirm(ctx, a, "pi_A", "resume", "pm_A"); !errors.Is(err, ErrInvalid) || writes != 1 {
		t.Fatalf("challenge bypass: %v writes=%d", err, writes)
	}
	if secret, err := s.Challenge(ctx, a, "pi_A", "pm_A"); err != nil || secret != "pi_A_secret_example" {
		t.Fatal("missing bound challenge")
	}
	if method, state, err := s.AttachedMethod(ctx, a, "pi_A"); err != nil || method != "pm_A" || state != RequiresAction {
		t.Fatal("missing bound original card method", err)
	}
	pi["status"] = "requires_confirmation"
	pi["payment_method"] = "pm_A"
	if err := s.Reconfirm(ctx, a, "pi_A", "resume", "pm_B"); !errors.Is(err, ErrMismatch) || writes != 1 {
		t.Fatal("replaced challenged method")
	}
	if err := s.Reconfirm(ctx, a, "pi_A", "resume", "pm_A"); !errors.Is(err, ErrUnknown) || writes != 2 || keys[0] == keys[1] {
		t.Fatalf("ambiguous resume: %v writes=%d", err, writes)
	}
	if got, err := s.Lookup(ctx, a, "pi_A"); err != nil || got.State != Captured {
		t.Fatalf("capture GET: %+v %v", got, err)
	}
	if err := s.Cancel(ctx, a, "pi_A", "cancel"); !errors.Is(err, ErrInvalid) || writes != 2 {
		t.Fatal("canceled captured intent")
	}
	pi["status"] = "requires_confirmation"
	pi["amount_received"] = 0
	pi["application_fee_amount"] = 1
	if err := s.Reconfirm(ctx, a, "pi_A", "resume", "pm_A"); !errors.Is(err, ErrMismatch) || writes != 2 {
		t.Fatal("confirmed altered fee")
	}
	delete(pi, "application_fee_amount")
	if err := s.Cancel(ctx, a, "pi_A", "cancel"); err != nil || writes != 3 {
		t.Fatalf("cancel %v writes=%d", err, writes)
	}
}

func TestDefinitiveStripeDeclineRequiresOriginalIntentAndMethod(t *testing.T) {
	a := stripeAttempt()
	pi := cardIntent(a, "requires_payment_method")
	s := testStripe(a.Merchant, fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Fatal("decline observer wrote")
		}
		json.NewEncoder(w).Encode(pi)
	}))
	for _, tc := range []struct {
		code, method string
		want         string
		bad          bool
	}{{"processing_error", "pm_A", "", false}, {"card_declined", "pm_A", "pm_A", false}, {"incorrect_cvc", "", "", true}} {
		pi["last_payment_error"] = map[string]any{"code": tc.code, "payment_method": map[string]string{"id": tc.method}}
		got, err := s.DeclinedMethod(t.Context(), a, "pi_A")
		if (err != nil) != tc.bad || got != tc.want {
			t.Fatal(tc, got, err)
		}
	}
	pi["amount"] = 9999
	if _, err := s.DeclinedMethod(t.Context(), a, "pi_A"); !errors.Is(err, ErrMismatch) {
		t.Fatal("foreign amount", err)
	}
}

func TestStripeRefundRecoversOnlyOriginalClaim(t *testing.T) {
	a := stripeAttempt()
	ctx := context.Background()
	claim := RefundClaim{Payment: "pi_A", Command: "refund-1", Amount: Money{Minor: 544, Currency: "USD"}}
	pi := cardIntent(a, "succeeded")
	pi["amount_received"] = 1088
	charge := map[string]any{"object": "charge", "id": "ch_A", "status": "succeeded", "captured": true, "amount_captured": 1088, "currency": "usd", "amount_refunded": 0, "disputed": false, "payment_intent": "pi_A", "livemode": false}
	pi["latest_charge"] = charge
	var re map[string]any
	var writes int
	s := testStripe(a.Merchant, fixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/payment_intents/pi_A":
			if r.URL.Query().Get("expand[]") != "latest_charge" {
				t.Error("no charge expansion")
			}
			json.NewEncoder(w).Encode(pi)
		case "POST /v1/refunds":
			writes++
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			key := r.Header.Get("Idempotency-Key")
			meta := r.PostForm.Get("metadata[merqa_refund]")
			if key == "" || meta == "" || len(r.PostForm) != 3 || r.PostForm.Get("payment_intent") != "pi_A" || r.PostForm.Get("amount") != "544" {
				t.Error("invalid refund request")
			}
			re = map[string]any{"id": "re_A", "object": "refund", "charge": "ch_A", "payment_intent": "pi_A", "metadata": map[string]string{"merqa_refund": meta}, "amount": 544, "currency": "usd", "status": "pending"}
			if writes == 2 {
				re["id"] = "re_B"
				re["status"] = "succeeded"
				charge["amount_refunded"] = 1088
				json.NewEncoder(w).Encode(re)
				return
			}
			charge["amount_refunded"] = 544
			w.WriteHeader(503)
		case "GET /v1/refunds":
			if r.URL.Query().Get("payment_intent") != "pi_A" {
				t.Error("unbound list")
			}
			json.NewEncoder(w).Encode(map[string]any{"object": "list", "has_more": false, "data": []any{re}})
		case "GET /v1/refunds/re_A", "GET /v1/refunds/re_B":
			json.NewEncoder(w).Encode(re)
		default:
			t.Error("unexpected request")
			w.WriteHeader(400)
		}
	}))
	charge["disputed"] = true
	if _, err := s.Refund(ctx, a, claim, nil); !errors.Is(err, ErrInvalid) || writes != 0 {
		t.Fatal("disputed payment refunded")
	}
	charge["disputed"] = false
	if _, err := s.Refund(ctx, a, claim, nil); !errors.Is(err, ErrUnauthorized) || writes != 0 {
		t.Fatal("dispatched without a ledger claim")
	}
	if _, err := s.Refund(ctx, a, claim, allowRefund); !errors.Is(err, ErrUnknown) || writes != 1 {
		t.Fatalf("missing receipt: %v writes=%d", err, writes)
	}
	got, err := s.RecoverRefund(ctx, a, claim)
	if err != nil || got.Reference != "re_A" || got.State != RefundPending || got.Amount != claim.Amount || writes != 1 {
		t.Fatalf("pending recovery: %+v %v", got, err)
	}
	if _, err := s.Refund(ctx, a, claim, allowRefund); !errors.Is(err, ErrMismatch) || writes != 1 {
		t.Fatal("stale balance refunded again")
	}
	re["status"] = "succeeded"
	got, err = s.LookupRefund(ctx, a, claim, "re_A")
	if err != nil || got.State != RefundSucceeded {
		t.Fatalf("refund lookup: %+v %v", got, err)
	}
	other := claim
	other.Command = "refund-2"
	other.PriorRefunded = 544
	if _, err = s.LookupRefund(ctx, a, other, "re_A"); !errors.Is(err, ErrMismatch) {
		t.Fatal("credited a different equal-amount refund")
	}
	re["amount"] = 543
	if _, err = s.LookupRefund(ctx, a, claim, "re_A"); !errors.Is(err, ErrMismatch) {
		t.Fatal("wrong refund amount")
	}
	if id, err := s.Refund(ctx, a, other, allowRefund); err != nil || id != "re_B" || writes != 2 {
		t.Fatalf("remaining claim: %q %v writes=%d", id, err, writes)
	}
	if last, err := s.LookupRefund(ctx, a, other, "re_B"); err != nil || last.State != RefundSucceeded || last.Amount.Minor+got.Amount.Minor != 1088 {
		t.Fatalf("second authoritative refund: %+v %v", last, err)
	}
}

func TestDisputesRequireOriginalCapturedCharge(t *testing.T) {
	a := stripeAttempt()
	pi := cardIntent(a, "succeeded")
	pi["amount_received"] = 1088
	charge := map[string]any{"id": "ch_A", "object": "charge", "livemode": false, "status": "succeeded", "captured": true, "amount_captured": 1088, "payment_intent": "pi_A", "currency": "usd", "disputed": true}
	pi["latest_charge"] = charge
	first := map[string]any{"object": "dispute", "id": "dp_A", "livemode": false, "payment_intent": "pi_A", "charge": "ch_A", "status": "won"}
	second := map[string]any{"object": "dispute", "id": "du_B", "livemode": false, "payment_intent": "pi_A", "charge": "ch_A", "status": "appeal_under_review"}
	list := map[string]any{"object": "list", "has_more": false, "data": []any{first, second}}
	s := testStripe(a.Merchant, fixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET /v1/payment_intents/pi_A?expand%5B%5D=latest_charge":
			json.NewEncoder(w).Encode(pi)
		case "GET /v1/disputes?limit=100&payment_intent=pi_A":
			json.NewEncoder(w).Encode(list)
		default:
			t.Errorf("unexpected dispute request %s %s", r.Method, r.URL.RequestURI())
			w.WriteHeader(400)
		}
	}))
	for status, want := range map[string]DisputeState{"appeal_under_review": DisputeOpen, "lost": DisputeLost, "warning_closed": DisputeCleared, "prevented": DisputeReview, "future_status": DisputeReview} {
		second["status"] = status
		got, err := s.LookupDisputes(t.Context(), a, "pi_A")
		if err != nil || len(got) != 2 || got["dp_A"] != DisputeCleared || got["du_B"] != want {
			t.Fatalf("%s: %+v %v", status, got, err)
		}
	}
	// A charge flag is not the decision on a known dispute.
	charge["disputed"] = false
	if got, err := s.LookupDisputes(t.Context(), a, "pi_A"); err != nil || got["dp_A"] != DisputeCleared {
		t.Fatalf("lost authoritative decision: %+v %v", got, err)
	}
	charge["disputed"] = true
	for _, bad := range []struct {
		obj   map[string]any
		key   string
		value any
	}{
		{list, "has_more", true}, {list, "data", []any{}}, {second, "charge", "ch_B"}, {second, "livemode", true}, {second, "payment_intent", "pi_B"}, {second, "id", "dp_A"}, {charge, "amount_captured", 1000},
	} {
		old := bad.obj[bad.key]
		bad.obj[bad.key] = bad.value
		if got, err := s.LookupDisputes(t.Context(), a, "pi_A"); err == nil || got != nil {
			t.Fatalf("accepted %s: %+v %v", bad.key, got, err)
		}
		bad.obj[bad.key] = old
	}
}

func TestStripeCardOnlyIntent(t *testing.T) {
	a := stripeAttempt()
	for _, tc := range []struct {
		name    string
		methods []string
		want    error
	}{
		{"card", []string{"card"}, nil},
		{"mixed", []string{"card", "link"}, ErrMismatch},
		{"other", []string{"link"}, ErrMismatch},
		{"missing", nil, ErrMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStripe(a.Merchant, fixture(t, func(w http.ResponseWriter, r *http.Request) {
				pi := cardIntent(a, "requires_payment_method")
				pi["allowed_payment_method_types"] = []string{"card"}
				pi["payment_method_types"] = tc.methods
				json.NewEncoder(w).Encode(pi)
			}))
			if _, err := s.Create(t.Context(), a, "create-card"); !errors.Is(err, tc.want) {
				t.Fatalf("create: %v, want %v", err, tc.want)
			}
			if _, err := s.Lookup(t.Context(), a, "pi_A"); !errors.Is(err, tc.want) {
				t.Fatalf("lookup: %v, want %v", err, tc.want)
			}
		})
	}
}
