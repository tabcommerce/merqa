package email

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestProviders(t *testing.T) {
	calls := 0
	c := Client{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.String() != "https://api.resend.com/emails" || r.Header.Get("Idempotency-Key") != "fixture" || body["html"] != "<p>Hello</p>" {
			t.Error("wrong API request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"mail-1"}`)), Header: http.Header{}}, nil
	})}}
	cfg := Config{Provider: "resend", APIKey: "re_fixture"}
	msg := Message{Key: "fixture", From: "Shop <shop@example.test>", To: []string{"customer@example.test"}, Subject: "Hello", HTML: "<p>Hello</p>"}
	out, err := c.Send(context.Background(), cfg, msg)
	if err != nil || out.Status != "accepted" || out.ID != "mail-1" {
		t.Fatalf("%+v %v", out, err)
	}
	msg.Subject = "Hello\r\nBcc:bad@example.test"
	if _, err = c.Send(context.Background(), cfg, msg); err == nil || calls != 1 {
		t.Fatal("header injection reached provider")
	}
	if err = (Config{Provider: "smtp", Host: "smtp.example.test", Port: 587, TLS: "none"}).Validate(); err == nil {
		t.Fatal("plaintext SMTP permitted")
	}
	cfg.Provider = "aliyun"
	if cfg.Validate() == nil {
		t.Fatal("invented provider accepted")
	}
}

// notifications.md "Provider": the platform sends only through the merchant's SMTP or Resend.
func TestWooTransportRemoved(t *testing.T) {
	if (Config{Provider: "woo"}).Validate() == nil {
		t.Fatal("woo transport still accepted")
	}
	if !(Config{Provider: "resend", APIKey: "re_x"}).Configured() || (Config{}).Configured() || (Config{Provider: "woo"}).Configured() {
		t.Fatal("Configured must mean a valid SMTP or Resend provider")
	}
}
