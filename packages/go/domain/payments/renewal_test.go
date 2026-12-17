package payments

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSignedRenewalSeparatesWorkerAuthority(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	contract := uuid.New()
	due := time.Now()
	intent := CheckoutIntent{Store: uuid.New(), Checkout: "native-2", Revision: 1, Attempt: 1, Mode: "test", Provider: "stripe", Prepare: uuid.New(), Change: uuid.New()}
	quote := json.RawMessage(`{"total":3599,"unit":3599,"shipping":0,"tax":0,"currency":"USD"}`)
	signed, err := SignRenewal(key, intent, contract, 2, 1, 1, 9, quote, due)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyRenewal(pub, signed, contract, 2, 1, 1, 9, json.RawMessage(`{"unit":3599,"shipping":0, "tax":0,"currency":"USD","total":3599}`), due); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyRenewal(pub, signed, contract, 2, 1, 2, 9, quote, due); err == nil {
		t.Fatal("rotated authorization accepted")
	}
	if _, err := VerifyRenewal(pub, signed, contract, 2, 1, 1, 9, json.RawMessage(`{"total":1}`), due); err == nil {
		t.Fatal("repriced command accepted")
	}
	other, _, _ := ed25519.GenerateKey(nil)
	if _, err := VerifyRenewal(other, signed, contract, 2, 1, 1, 9, quote, due); err == nil {
		t.Fatal("unrelated signer accepted")
	}
	if _, err := VerifyRenewal(pub, signed, contract, 2, 1, 1, 9, quote, due.Add(time.Second)); err == nil {
		t.Fatal("altered due time accepted")
	}
	intent.Mode = "live"
	if _, err := SignRenewal(key, intent, contract, 2, 1, 1, 9, quote, due); err == nil {
		t.Fatal("live renewal signed")
	}
}

func TestPurchaseRetryRequiresSpecificAuthorization(t *testing.T) {
	a := CheckoutIntent{Store: uuid.New(), Checkout: uuid.NewString(), Revision: 1, Attempt: 2, Provider: "stripe", Mode: "test"}
	r := PurchaseRetry{Contract: uuid.New(), CustomerID: 9, Cycle: 2, Version: 4, Quote: RenewalQuote{Unit: 9, Total: 9, Currency: "USD"}}
	in := CheckoutSubmission{Audience: PurchaseRetryAudience, Retry: &r, Intent: a}
	if !in.ValidAudience() {
		t.Fatal("authorized retry rejected")
	}
	in.Audience = CheckoutAudience
	if in.ValidAudience() {
		t.Fatal("ordinary checkout authorized retry")
	}
	in.Audience = PurchaseRetryAudience
	in.Continue = true
	if in.ValidAudience() {
		t.Fatal("continuation used as new confirmation")
	}
	in.Continue = false
	in.Intent.Attempt = 3
	if in.ValidAudience() {
		t.Fatal("more than one retry allowed")
	}
}

func TestPurchaseRetrySignsAmountAndShopper(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	store := uuid.New()
	a := CheckoutIntent{Store: store, Checkout: uuid.NewString(), Revision: 1, Attempt: 2, Provider: "stripe", Mode: "test"}
	retry := PurchaseRetry{Contract: uuid.New(), CustomerID: 9, Version: 2, Cycle: 1, Quote: RenewalQuote{Unit: 799, Total: 799, Currency: "USD"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		sig, e := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(r.Header.Get("Authorization"), "Signature "))
		var in CheckoutSubmission
		if err != nil || e != nil || !ed25519.Verify(pub, raw, sig) || json.Unmarshal(raw, &in) != nil || !in.ValidAudience() || in.Retry == nil || *in.Retry != retry || in.PaymentMethod != "pm_new" || in.Admission.Source == ([32]byte{}) || in.Admission.Request == uuid.Nil {
			t.Error("retry lost its signed owner, amount or shopper provenance")
		}
		_ = json.NewEncoder(w).Encode(CheckoutResult{Order: 42})
	}))
	defer server.Close()
	client, err := NewCheckoutClient(strings.TrimPrefix(server.URL, "http://"), key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.RetryPurchase(t.Context(), a, "pm_new", retry); err == nil {
		t.Fatal("retry without shopper")
	}
	ctx, err := client.WithShopper(t.Context(), store, "192.0.2.1", "verified")
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := client.RetryPurchase(ctx, a, "pm_new", retry); err != nil || reply.Order != 42 {
		t.Fatal(err, reply.Order)
	}
}
