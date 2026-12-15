package orders

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	ledger "tabcommerce.io/api/internal/modules/paymentledger"
	p "tabcommerce.io/platform/payments"
)

// Only the provider HTTP transport is substituted. The real adapters validate
// the capture, acquire the dispatch fence, POST the refund and read it back.
type merchantRefunds struct {
	t                               *testing.T
	checkout, binding, account, key string
	state                           p.RefundState
	sent                            chan time.Time
	writes                          int
}

func (m *merchantRefunds) resolve(ctx context.Context, merchant p.Merchant) (ledger.RefundProvider, error) {
	a := p.Attempt{Merchant: merchant, Checkout: m.checkout, Revision: 1, Number: 1, Amount: p.Money{Currency: "EUR", Minor: 2380}}
	raw, _ := json.Marshal(a)
	m.binding = fmt.Sprintf("%x", sha256.Sum256(raw))
	m.account = merchant.Account
	switch merchant.Provider {
	case "stripe":
		return p.NewStripeRestricted(ctx, merchant, "rk_test_fixture", m)
	case "paypal":
		return p.NewPayPalDirect(ctx, merchant, `{"client_id":"test","client_secret":"fixture"}`, m)
	default:
		return nil, p.ErrInvalid
	}
}
func (m *merchantRefunds) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	w.Header().Set("Content-Type", "application/json")
	stripeRefund := func() {
		fmt.Fprintf(w, `{"id":"re_%d","object":"refund","charge":"ch_test","payment_intent":"pi_capture","metadata":{"merqa_refund":%q},"amount":2380,"currency":"eur","status":%q}`, m.writes, m.key, m.state)
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/account":
		fmt.Fprintf(w, `{"id":%q,"object":"account"}`, m.account)
	case "GET /v1/payment_intents/pi_capture":
		fmt.Fprintf(w, `{"id":"pi_capture","object":"payment_intent","livemode":false,"currency":"eur","amount":2380,"amount_received":2380,"status":"succeeded","metadata":{"merqa_attempt":%q},"confirmation_method":"manual","capture_method":"automatic","payment_method_types":["card"],"latest_charge":{"id":"ch_test","object":"charge","payment_intent":"pi_capture","livemode":false,"status":"succeeded","captured":true,"amount_captured":2380,"currency":"eur","amount_refunded":0,"disputed":false}}`, m.binding)
	case "POST /v1/refunds":
		m.key = r.FormValue("metadata[merqa_refund]")
		if m.key == "" || r.Header.Get("Idempotency-Key") != m.key || r.FormValue("amount") != "2380" || r.FormValue("payment_intent") != "pi_capture" {
			m.t.Error("unbound Stripe refund")
		}
		m.writes++
		if m.sent != nil {
			m.sent <- time.Now()
		}
		stripeRefund()
	case fmt.Sprintf("GET /v1/refunds/re_%d", m.writes):
		stripeRefund()
	case "POST /v1/oauth2/token":
		fmt.Fprint(w, `{"access_token":"fixture","expires_in":3600,"token_type":"Bearer"}`)
	case "GET /v2/checkout/orders/ORDER":
		fmt.Fprintf(w, `{"id":"ORDER","status":"COMPLETED","intent":"CAPTURE","purchase_units":[{"custom_id":%q,"amount":{"currency_code":"EUR","value":"23.80"},"payments":{"captures":[{"id":"pi_capture","amount":{"currency_code":"EUR","value":"23.80"},"final_capture":true,"status":"COMPLETED"}]}}],"payment_source":{"paypal":{}}}`, m.binding)
	case "POST /v2/payments/captures/pi_capture/refund":
		var body struct {
			Custom string `json:"custom_id"`
			Amount struct {
				Currency string `json:"currency_code"`
				Value    string
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, err
		}
		m.key = r.Header.Get("PayPal-Request-Id")
		if m.key == "" || body.Custom != m.key || body.Amount.Currency != "EUR" || body.Amount.Value != "23.80" {
			m.t.Error("unbound PayPal refund")
		}
		m.writes++
		fmt.Fprintf(w, `{"id":"REF%d"}`, m.writes)
	case fmt.Sprintf("GET /v2/payments/refunds/REF%d", m.writes):
		status := strings.ToUpper(string(m.state))
		if m.state == p.RefundSucceeded {
			status = "COMPLETED"
		}
		fmt.Fprintf(w, `{"id":"REF%d","status":%q,"custom_id":%q,"amount":{"currency_code":"EUR","value":"23.80"},"links":[{"rel":"up","href":"https://api-m.sandbox.paypal.com/v2/payments/captures/pi_capture"}]}`, m.writes, status, m.key)
	default:
		return nil, fmt.Errorf("unexpected provider request %s %s", r.Method, r.URL.Path)
	}
	return w.Result(), nil
}
