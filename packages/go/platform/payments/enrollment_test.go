package payments

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"tabcommerce.io/platform/sealedbox"
	"testing"
)

func TestEnrollRestrictedRequiresPaymentBoxStateAndOriginalAccount(t *testing.T) {
	k, _ := sealedbox.GenerateKey()
	m := stripeAttempt().Merchant
	calls := 0
	acct := "acct_other"
	p := RestrictedEnrollment{Key: k, Transport: fixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" || r.URL.Path != "/v1/account" || r.Header.Get("Authorization") != "Bearer rk_test_original" || r.Header.Get("Stripe-Account") != "" {
			t.Fatal("wrong probe")
		}
		fmt.Fprintf(w, `{"object":"account","id":%q}`, acct)
	})}
	const state = "only-this-ceremony"
	cipher, _ := k.Public().Seal([]byte(`{"state":"only-this-ceremony","key":"rk_test_original"}`))
	proof := base64.StdEncoding.EncodeToString(cipher)
	if _, _, err := p.Verify(t.Context(), m, "", "other-state", proof); err == nil || calls != 0 {
		t.Fatal("replayed sealed key")
	}
	if _, _, err := p.Verify(t.Context(), m, "", state, "rk_test_original"); err == nil || calls != 0 {
		t.Fatal("accepted plaintext")
	}
	if _, _, err := p.Verify(t.Context(), m, "", state, proof); err == nil || calls != 1 {
		t.Fatal("wrong original account")
	}
	acct = m.Account
	g, _, err := p.Verify(t.Context(), m, "", state, proof)
	if err != nil || g.Merchant != m || g.Credential != "rk_test_original" {
		t.Fatal("original account not enrolled", err)
	}
}
