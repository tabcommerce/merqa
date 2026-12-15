package paymentledger

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

type enrollmentAccountProbe func(*http.Request) (*http.Response, error)

func (f enrollmentAccountProbe) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSignedEnrollmentRestrictedKeyStaysInPayments(t *testing.T) {
	for _, mode := range []string{"test", "live"} {
		t.Run("paypal-"+mode, func(t *testing.T) { checkDirectEnrollment(t, "paypal", mode) })
	}
	checkDirectEnrollment(t, "stripe", "test")
}
func checkDirectEnrollment(t *testing.T, provider, mode string) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	t.Cleanup(func() {
		if _, err := db.Exec(context.Background(), `DELETE FROM commerce.payment_grants`); err != nil {
			t.Error(err)
		}
	})
	k, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	const credential = "rk_test_original"
	reads := 0
	var p EnrollmentProvider = payments.RestrictedEnrollment{Key: k, Transport: enrollmentAccountProbe(func(r *http.Request) (*http.Response, error) {
		reads++
		if r.Method != "GET" || r.URL.String() != "https://api.stripe.com/v1/account" || r.Header.Get("Authorization") != "Bearer "+credential {
			t.Fatal("not an original account read")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"object":"account","id":"acct_original"}`))}, nil
	})}
	if provider == "paypal" {
		body, err := os.ReadFile("../../../testdata/checkout/paypal_token.json")
		if err != nil {
			t.Fatal(err)
		}
		p = payments.PayPalEnrollment{Key: k, Transport: enrollmentAccountProbe(func(r *http.Request) (*http.Response, error) {
			reads++
			host := "api-m.sandbox.paypal.com"
			if mode == "live" {
				host = "api-m.paypal.com"
			}
			if r.Method != "POST" || r.URL.Host != host || r.URL.Path != "/v1/oauth2/token" {
				t.Fatal("wrong PayPal enrollment probe")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
		})}
	}
	svc := NewEnrollment(Grants{DB: db, Key: k}, pub, func(string, string) EnrollmentProvider { return p })
	c := EnrollmentCommand{Store: store, Owner: uuid.New(), Request: uuid.New(), Source: strings.Repeat("b", 64), Session: strings.Repeat("a", 64), Host: "shop.example", Provider: provider, Mode: mode, Account: "acct_original"}
	invoke := func(op string) EnrollmentResult {
		t.Helper()
		raw, _ := json.Marshal(enrollmentIntent{enrollmentAudience + op, time.Now().Unix(), c})
		v, err := svc.Signed(t.Context(), op, raw, ed25519.Sign(priv, raw))
		out, _ := json.Marshal(v)
		if err != nil || bytes.Contains(raw, []byte(credential)) || bytes.Contains(out, []byte(credential)) {
			t.Fatal("unexpected signed request or result", op, err)
		}
		return v
	}
	start := invoke("start")
	box, err := sealedbox.ParsePublicKey(start.PublicKey)
	if err != nil || start.State == "" || start.AuthorizeURL != "" {
		t.Fatal("expected payments public key and state", err)
	}
	c.State = start.State
	fields := map[string]string{"state": c.State, "key": credential}
	if provider == "paypal" {
		fields = map[string]string{"state": c.State, "client_id": store.String(), "client_secret": credential}
	}
	msg, _ := json.Marshal(fields)
	sealed, err := box.Seal(msg)
	if err != nil {
		t.Fatal(err)
	}
	c.Proof = base64.StdEncoding.EncodeToString(sealed)
	if !invoke("finish").Active || reads != 1 {
		t.Fatal("could not enroll the verified key")
	}
	// A fresh owner session gets only the public coordinates from the account list.
	c.Request = uuid.Nil
	c.Session = strings.Repeat("c", 64)
	c.Generation = start.Generation
	if provider == "paypal" && (invoke("activate").CheckoutSelection != "selected" || invoke("disable").CheckoutSelection != "disabled") {
		t.Fatal("checkout selection not updated")
	}
	c.Proof, c.Host, c.State = "", "", ""
	if !invoke("status").Active || invoke("revoke").Active || invoke("status").Active || reads != 1 {
		t.Fatal("local status/revoke did not isolate the original key")
	}
}
