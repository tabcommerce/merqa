package bootstrap

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
)

type customerMailbox func(*http.Request) (*http.Response, error)

func (m customerMailbox) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }

func TestCustomerLetterOnlyOnceAtCurrentSource(t *testing.T) {
	ctx, db := t.Context(), pgtest.PristinePool(t)
	store := pgtest.Store(t, db)
	source := store
	key, _ := sealedbox.GenerateKey()
	secret := strings.Repeat("a3", 32)
	raw, _ := json.Marshal(email.Config{Provider: "resend", From: "shop@example.test", APIKey: "fixture"})
	sealed, _ := key.Public().Seal(raw)
	if _, err := db.Exec(ctx, `INSERT INTO notification_settings(sealed_config,verified_revision) VALUES($1,1)`, sealed); err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	calls := 0
	http.DefaultTransport = customerMailbox(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		if r.URL.Host != "api.resend.com" || !bytes.Contains(raw, []byte("165283")) || !bytes.Contains(raw, []byte("buyer@example.test")) {
			t.Error("unexpected mail")
		}
		calls++
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"id":"accepted"}`))}, nil
	})
	if err := eventbus.Initialize(ctx, db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	if err := riverqueue.Migrate(ctx, db, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	role := roletest.Committed(t, db, "../../../../db/roles/api.sql", "p5_mail_")
	if _, err := role.Exec(ctx, `SELECT code_hash FROM customer_signin_codes`); !roletest.InsufficientPrivilege(err) {
		t.Fatal("API can read sign-in codes", err)
	}
	sc := &svc.ServiceContext{DB: role, Logger: slog.New(slog.DiscardHandler), SealingKey: key, Now: time.Now, Config: svc.Config{CustomerCodeMailKey: secret, Environment: "development", PreviewOrigin: "https://{token}.preview.test"}}
	srv := httptest.NewTLSServer(newRouter(sc))
	defer srv.Close()
	l := notifications.CustomerLetter{Store: store, Source: source, Delivery: uuid.New(), At: time.Now().Unix(), Email: "buyer@example.test", Code: "165283"}
	post := func(l notifications.CustomerLetter, sign bool) int {
		t.Helper()
		raw, _ := json.Marshal(l)
		r, _ := http.NewRequest("POST", srv.URL+notifications.CustomerCodePath, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		if sign {
			r.Header.Set("X-Merqa-Letter", notifications.CustomerLetterMAC(secret, raw))
		}
		resp, err := srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if status := post(l, false); status != 403 {
		t.Fatalf("unsigned letter: %d", status)
	}
	oldLetter := l
	oldLetter.At -= 65
	if post(oldLetter, true) != 400 {
		t.Fatal("stale letter accepted")
	}
	for range 2 {
		if status := post(l, true); status != 204 {
			t.Fatalf("signed letter: %d", status)
		}
	}
	var state string
	if err := db.QueryRow(ctx, `SELECT state FROM notification_deliveries WHERE event_id=$1`, l.Delivery).Scan(&state); err != nil || state != "accepted" {
		t.Fatal("missing acceptance", state, err)
	}
	l.Source = uuid.New()
	l.Delivery = uuid.New()
	if post(l, true) != 204 {
		t.Fatal("wrong source")
	}
	l.Source = source
	if _, err := db.Exec(ctx, `UPDATE notification_settings SET verified_revision=0 WHERE true`); err != nil {
		t.Fatal(err)
	}
	if post(l, true) != 204 {
		t.Fatal("no provider")
	}
	if err := db.QueryRow(ctx, `SELECT failure_reason FROM notification_deliveries WHERE event_id=$1`, l.Delivery).Scan(&state); err != nil || state != "customer_code_no_provider" {
		t.Fatal("wrong source claimed mail or no failure receipt", state, err)
	}
	if calls != 1 {
		t.Fatalf("mail calls: %d", calls)
	}
}
