package payments

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestReplenishmentProbe(t *testing.T) {
	for _, tc := range []struct {
		name, fail string
		want       error
	}{
		{"direct", "", nil},
		{"multiple missing reads", "permissions", ErrUnauthorized},
		{"customer permission", "customers", ErrUnauthorized},
		{"setup permission", "setup_intents", ErrUnauthorized},
		{"other customer", "foreign", ErrMismatch},
		{"intent customer changed", "intent_customer", ErrMismatch},
		{"intent setup removed", "intent_setup", ErrMismatch},
		{"live binding", "live", ErrMismatch},
		{"wrong amount", "amount", ErrMismatch},
		{"wrong saved method", "method", ErrMismatch},
		{"lost confirmation", "lost", nil},
		{"unknown confirmation", "unknown", ErrUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var created, confirmed, reads, preflight int
			keys := map[string]bool{}
			state := map[string]any{}
			transport := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Stripe-Account") != "" || r.Header.Get("Stripe-Version") != stripeVersion || r.Header.Get("Authorization") != "Bearer rk_test_fixture" {
					t.Error("unbound request")
				}
				r.ParseForm()
				path := strings.TrimPrefix(r.URL.Path, "/v1/")
				post := r.Method == "POST"
				if post {
					key := r.Header.Get("Idempotency-Key")
					if key == "" || keys[key] {
						t.Error("missing or reused operation key")
					}
					keys[key] = true
				}
				if !post && (r.URL.Query().Get("limit") == "1" || path == "payment_methods/pm_card_visa") {
					preflight++
					if tc.fail == "permissions" && path != "payment_intents" {
						http.Error(w, "sensitive", 403)
						return
					}
					if path == "payment_methods/pm_card_visa" {
						fmt.Fprint(w, `{"object":"payment_method","livemode":false,"type":"card","id":"pm_card_visa"}`)
					} else {
						fmt.Fprint(w, `{"object":"list","data":[]}`)
					}
					return
				}
				if tc.fail == path {
					http.Error(w, "sensitive", 403)
					return
				}
				switch {
				case path == "account":
					fmt.Fprint(w, `{"object":"account","id":"acct_A"}`)
					return
				case path == "customers" && post:
					fmt.Fprint(w, `{"object":"customer","id":"cus_A","livemode":false}`)
					return
				case path == "setup_intents" && post:
					if r.Form.Get("allowed_payment_method_types[]") != "card" || r.Form.Get("usage") != "off_session" || r.Form.Get("confirm") != "true" || r.Form.Get("customer") != "cus_A" || r.Form.Get("payment_method") != "pm_card_mastercard" {
						t.Error("incorrect replacement")
					}
					state = map[string]any{"id": "seti_A", "object": "setup_intent", "customer": "cus_A", "payment_method": "pm_B", "usage": "off_session", "status": "succeeded", "livemode": false}
				case path == "setup_intents/seti_A" && !post:
				case strings.HasPrefix(path, "payment_methods/") && !post:
					customer := "cus_A"
					if tc.fail == "foreign" {
						customer = "cus_B"
					}
					json.NewEncoder(w).Encode(map[string]any{"id": strings.TrimPrefix(path, "payment_methods/"), "object": "payment_method", "type": "card", "customer": customer, "livemode": tc.fail == "live"})
					return
				case path == "payment_intents" && post:
					created++
					if r.Form.Get("customer") != "cus_A" || r.Form.Get("confirmation_method") != "manual" || r.Form.Get("confirm") != "" || r.Form.Get("allowed_payment_method_types[]") != "card" || (r.Form.Get("setup_future_usage") == "off_session") != (created == 1) {
						t.Error("incorrect creation")
					}
					state = map[string]any{"id": fmt.Sprintf("pi_%d", created), "object": "payment_intent", "livemode": false, "amount": 3599, "currency": "usd", "amount_received": 0, "customer": "cus_A", "setup_future_usage": r.Form.Get("setup_future_usage"), "status": "requires_payment_method", "metadata": map[string]string{"merqa_attempt": r.Form.Get("metadata[merqa_attempt]")}, "confirmation_method": "manual", "capture_method": "automatic", "payment_method_types": []string{"card"}}
				case path == fmt.Sprintf("payment_intents/pi_%d/confirm", created) && post:
					confirmed++
					if r.Form.Get("payment_method") != []string{"", "pm_card_visa", "pm_B", "pm_card_authenticationRequired"}[created] || (r.Form.Get("off_session") == "true") != (created > 1) {
						t.Error("incorrect confirmation")
					}
					state["payment_method"] = []string{"", "pm_A", "pm_B", "pm_C"}[created]
					state["status"] = "succeeded"
					state["amount_received"] = 3599
					if created == 3 {
						state["status"] = "requires_action"
						state["amount_received"] = 0
						http.Error(w, "sensitive", 402)
						return
					}
					if created == 2 && (tc.fail == "lost" || tc.fail == "unknown") {
						http.Error(w, "sensitive", 502)
						return
					}
				case path == fmt.Sprintf("payment_intents/pi_%d", created) && !post:
					reads++
					if created == 1 && tc.fail == "intent_customer" {
						state["customer"] = "cus_B"
					}
					if created == 1 && tc.fail == "intent_setup" {
						delete(state, "setup_future_usage")
					}
					if created == 2 && confirmed == 2 {
						switch tc.fail {
						case "amount":
							state["amount"] = 4000
						case "method":
							state["payment_method"] = "pm_other"
						case "unknown":
							http.Error(w, "sensitive", 503)
							return
						}
					}
				default:
					t.Error("unexpected operation")
					w.WriteHeader(400)
					return
				}
				json.NewEncoder(w).Encode(state)
			})
			err := probeReplenishment(t.Context(), "acct_A", "rk_test_fixture", "run1", transport, t.Log)
			if !errors.Is(err, tc.want) || strings.Contains(fmt.Sprint(err), "sensitive") {
				t.Fatalf("probe: %v", err)
			}
			if (tc.fail == "intent_customer" || tc.fail == "intent_setup") && (reads != 1 || confirmed != 0) {
				t.Fatal("intent binding failure reached confirmation")
			}
			if preflight != 4 {
				t.Fatal("incomplete preflight")
			}
			if tc.fail == "permissions" && (len(keys) > 0 || !strings.Contains(err.Error(), "customers") || !strings.Contains(err.Error(), "setup_intents") || !strings.Contains(err.Error(), "payment_methods")) {
				t.Fatal("missing capability report or attempted to write")
			}
			if err == nil && (created != 3 || confirmed != 3 || reads != 6) {
				t.Fatal(created, confirmed, reads)
			}
			if err != nil && confirmed > 2 {
				t.Fatal("continued after failure")
			}
		})
	}
}

func TestReplenishmentProbeNeverUsesLiveOrFullAccessKeys(t *testing.T) {
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network request"); return nil, nil })
	for _, key := range []string{"rk_live_fixture", "sk_test_fixture", "sk_live_fixture", ""} {
		if err := probeReplenishment(t.Context(), "acct_A", key, "run1", transport, t.Log); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
}
