package serverruntime

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"testing"
)

type captureConfirmation func(*http.Request) (*http.Response, error)

func (c captureConfirmation) RoundTrip(req *http.Request) (*http.Response, error) { return c(req) }
func TestNewsletterConfirmationUsesVerifiedProvider(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	key, _ := sealedbox.GenerateKey()
	cfg, err := key.Public().Seal([]byte(`{"provider":"resend","from":"store@example.test","api_key":"fixture"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO notification_settings(sealed_config,verified_revision) VALUES($1,1)", cfg); err != nil {
		t.Fatal(err)
	}
	confirm, leave := strings.Repeat("a", 64), strings.Repeat("b", 64)
	sent := false
	sender := &email.Client{HTTP: &http.Client{Transport: captureConfirmation(func(r *http.Request) (*http.Response, error) {
		var m struct {
			To   []string
			HTML string
		}
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			t.Fatal(err)
		}
		if len(m.To) != 1 || m.To[0] != "guest@example.test" || !strings.Contains(m.HTML, "https://shop.test/subscriptions/#confirm="+confirm) || !strings.Contains(m.HTML, "#unsubscribe="+leave) {
			t.Fatal("missing recipient or confirmation links")
		}
		sent = true
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"mail-fixture"}`))}, nil
	})}}
	if err := SubscriptionConfirmationSender(db, key, sender)(ctx, store, "guest@example.test", "https://shop.test", confirm, leave); err != nil || !sent {
		t.Fatal("confirm mail", err)
	}
}

// R1: a suppressed address gets no confirmation mail, and the form answers as for anyone else.
func TestNewsletterConfirmationSkipsSuppressedAddresses(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	key, _ := sealedbox.GenerateKey()
	cfg, _ := key.Public().Seal([]byte(`{"provider":"resend","from":"store@example.test","api_key":"fixture"}`))
	if _, err := db.Exec(ctx, "INSERT INTO notification_settings(sealed_config,verified_revision) VALUES($1,1)", cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO email_suppressions(address,reason) VALUES('guest@example.test','complained')"); err != nil {
		t.Fatal(err)
	}
	sender := &email.Client{HTTP: &http.Client{Transport: captureConfirmation(func(*http.Request) (*http.Response, error) {
		t.Fatal("confirmation mail sent to a suppressed address")
		return nil, nil
	})}}
	if err := SubscriptionConfirmationSender(db, key, sender)(ctx, store, "guest@example.test", "https://shop.test", strings.Repeat("a", 64), strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
}
