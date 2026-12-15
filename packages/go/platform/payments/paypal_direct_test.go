package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"tabcommerce.io/platform/sealedbox"
	"testing"
	"time"
)

func TestPayPalBrowserEnvelope(t *testing.T) {
	k, err := sealedbox.ParsePrivateKey("BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcTvk/q6vIEx/0zWPycAHIYgdF0J4EoIn7GdPN/f+l7bQ==")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"test", "live"} {
		m := stripeAttempt().Merchant
		m.Provider = "paypal"
		m.Mode = mode
		host := "api-m.sandbox.paypal.com"
		if mode == "live" {
			host = "api-m.paypal.com"
		}
		p := PayPalEnrollment{Key: k, Transport: fixtureAt(t, host, func(w http.ResponseWriter, r *http.Request) {
			id, secret, ok := r.BasicAuth()
			if !ok || id != "client" || secret != "secret" || r.FormValue("grant_type") != "client_credentials" || r.URL.Path != "/v1/oauth2/token" {
				t.Error("wrong token request")
			}
			fmt.Fprint(w, `{"access_token":"test-token","expires_in":3600,"token_type":"Bearer"}`)
		})}
		const proof = "V9tLNZ8jrl4Ubk4lEgVnBHIlBjSMFQwUdT0Mkz0E1CH+9QJsCRJbYDbXKQQew+KYWLOAT5TrW7IiiKA3E4USa9j9M37usYIEEqdSG9KPdPPHuzMc8BBYTpFfWCXiTw1Tjv/C0KYiXqWUQit2hQvlHIvXDA=="
		if _, _, err := p.Verify(t.Context(), m, "shop.example", "wrong", proof); !errors.Is(err, ErrUnauthorized) {
			t.Fatal(err)
		}
		grant, ttl, err := p.Verify(t.Context(), m, "shop.example", "challenge", proof)
		if err != nil || !grant.Valid() || ttl != 0 || grant.Credential != `{"client_id":"client","client_secret":"secret"}` {
			t.Fatal("invalid grant", err)
		}
	}
}
func TestPayPalConcurrentResolveAndRetry(t *testing.T) {
	a := stripeAttempt()
	a.Provider = "paypal"
	var exchanges, reads atomic.Int32
	peer := fixtureAt(t, "api-m.sandbox.paypal.com", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/oauth2/token" {
			n := exchanges.Add(1)
			fmt.Fprintf(w, `{"access_token":"tok%d","expires_in":3600,"token_type":"Bearer"}`, n)
			return
		}
		reads.Add(1)
		w.WriteHeader(401)
	})
	cred := fmt.Sprintf(`{"client_id":"parallel%d","client_secret":"test"}`, time.Now().UnixNano())
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() {
			if _, err := NewPayPalDirect(t.Context(), a.Merchant, cred, peer); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	p, err := NewPayPalDirect(t.Context(), a.Merchant, cred, peer)
	if err != nil || exchanges.Load() != 1 {
		t.Fatalf("concurrent token exchanges=%d err=%v", exchanges.Load(), err)
	}
	_, err = p.CheckoutOrder(t.Context(), a, "ORDER")
	if !errors.Is(err, ErrUnauthorized) || reads.Load() != 2 || exchanges.Load() != 2 {
		t.Fatal("retry budget", err)
	}
}
func TestDirectWalletLifecycle(t *testing.T) {
	a := stripeAttempt()
	a.Provider = "paypal"
	status := "CREATED"
	capture := ""
	refund := ""
	refundKey := a.key("refund", "cmd")
	fences := 0
	order := func() map[string]any {
		history := map[string]any{}
		if capture != "" {
			history["captures"] = []any{map[string]any{"id": "CAP", "amount": moneyValue(a.Amount), "final_capture": true, "status": capture}}
		}
		if refund != "" {
			history["refunds"] = []any{map[string]any{"id": refund, "custom_id": refundKey, "amount": moneyValue(a.Amount), "status": "COMPLETED"}}
		}
		return map[string]any{"id": "ORDER", "status": status, "intent": "CAPTURE", "purchase_units": []any{map[string]any{"custom_id": a.binding(), "amount": moneyValue(a.Amount), "payments": history}}, "payment_source": map[string]any{"paypal": map[string]string{}}, "links": []any{map[string]string{"rel": "approve", "href": "https://www.sandbox.paypal.com/checkoutnow?token=ORDER"}}}
	}
	peer := fixtureAt(t, "api-m.sandbox.paypal.com", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PayPal-Auth-Assertion") != "" {
			t.Error("unexpected partner header")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/oauth2/token":
			fmt.Fprint(w, `{"access_token":"wallet","expires_in":3600,"token_type":"Bearer"}`)
		case "POST /v2/checkout/orders":
			var payload struct {
				Units []paypalUnit `json:"purchase_units"`
			}
			if json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload.Units) != 1 || payload.Units[0].Amount != moneyValue(a.Amount) || payload.Units[0].Custom != a.binding() || r.Header.Get("PayPal-Request-Id") != a.key("create", "cmd") {
				t.Error("wrong create command")
			}
			fmt.Fprint(w, `{"id":"ORDER"}`)
		case "GET /v2/checkout/orders/ORDER":
			if r.URL.Query().Has("fields") {
				// A payment_source projection can omit all order facts except the ID.
				fmt.Fprint(w, `{"id":"ORDER"}`)
				return
			}
			json.NewEncoder(w).Encode(order())
		case "POST /v2/checkout/orders/ORDER/capture":
			if fences != 1 {
				t.Error("capture before renewal")
			}
			status = "COMPLETED"
			capture = "COMPLETED"
			fmt.Fprint(w, `{"id":"ORDER"}`)
		case "POST /v2/payments/captures/CAP/refund":
			if fences != 2 || r.Header.Get("PayPal-Request-Id") != refundKey {
				t.Error("refund not fenced")
			}
			refund = "REF"
			capture = "REFUNDED"
			fmt.Fprint(w, `{"id":"REF"}`)
		case "GET /v2/payments/refunds/REF":
			fmt.Fprintf(w, `{"id":"REF","status":"COMPLETED","custom_id":%q,"amount":{"currency_code":"USD","value":"10.88"},"links":[{"rel":"up","href":"https://api-m.sandbox.paypal.com/v2/payments/captures/CAP"}]}`, refundKey)
		case "GET /v1/customer/disputes":
			fmt.Fprint(w, `{"items":[{"dispute_id":"DIS"}]}`)
		case "GET /v1/customer/disputes/DIS":
			fmt.Fprint(w, `{"dispute_id":"DIS","status":"UNDER_REVIEW","disputed_transactions":[{"seller_transaction_id":"CAP"}]}`)
		default:
			t.Error("unexpected operation", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	})
	ctx := context.Background()
	p, err := NewPayPalDirect(ctx, a.Merchant, `{"client_id":"wallet","client_secret":"secret"}`, peer)
	if err != nil {
		t.Fatal(err)
	}
	p, err = p.WithStorefront("shop.example")
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Create(ctx, a, "cmd")
	if err != nil || id != "ORDER" {
		t.Fatal(id, err)
	}
	if link, err := p.ApprovalURL(ctx, a, id); link == "" || err != nil {
		t.Fatal(err)
	}
	if obs, err := p.Abandon(ctx, a, id); err != nil || obs.State != Canceled {
		t.Fatal(obs, err)
	}
	status = "APPROVED"
	if err = p.Capture(ctx, a, id, "capture", func(context.Context, Attempt, string, string) error { fences++; return nil }); err != nil {
		t.Fatal(err)
	}
	if obs, err := p.LookupCapture(ctx, a, id); err != nil || obs.State != Captured || obs.Reference != "CAP" {
		t.Fatal(obs, err)
	}
	c := RefundClaim{Order: id, Payment: "CAP", Amount: a.Amount, Command: "cmd"}
	if ref, err := p.Refund(ctx, a, c, func() error { fences++; return nil }); err != nil || ref != "REF" {
		t.Fatal(ref, err)
	}
	if obs, err := p.RecoverRefund(ctx, a, c); err != nil || obs.State != RefundSucceeded {
		t.Fatal(obs, err)
	}
	if rows, err := p.LookupDisputes(ctx, a, id, "CAP"); err != nil || rows["DIS"] != DisputeOpen {
		t.Fatal(rows, err)
	}
}

func TestPayPalRefundWriteClassification(t *testing.T) {
	r := paypalRefundWrite{}
	for _, tc := range []struct {
		status            int
		body              string
		refused, deferred bool
	}{
		{400, `{"name":"INVALID_REQUEST"}`, true, false},
		{422, `{"name":"UNPROCESSABLE_ENTITY"}`, true, false},
		{422, `{"name":"UNPROCESSABLE_ENTITY","details":[{"issue":"DUPLICATE_REQUEST_ID"}]}`, false, false},
		{429, `{"name":"RATE_LIMIT_REACHED"}`, false, true},
		{429, `{}`, false, false},
		{500, `{"name":"INVALID_REQUEST"}`, false, false},
	} {
		err := r.rejected(tc.status, http.Header{"Retry-After": {"120"}}, []byte(tc.body))
		var deferred Deferred
		if errors.Is(err, ErrRefused) != tc.refused || errors.As(err, &deferred) != tc.deferred || tc.deferred && deferred.After != 2*time.Minute {
			t.Errorf("%d: %v", tc.status, err)
		}
	}
}
func TestPayPalIncompleteCaptureCannotCancel(t *testing.T) {
	a := stripeAttempt()
	a.Provider = "paypal"
	o := paypalOrder{Status: "COMPLETED", Units: []paypalUnit{{}}}
	if _, err := o.observe(a); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	o.Units[0].Payments.Captures = []paypalPayment{{ID: "CAP", Amount: moneyValue(a.Amount), Status: "COMPLETED"}}
	if _, err := o.observe(a); !errors.Is(err, ErrMismatch) {
		t.Fatal(err)
	}
}
