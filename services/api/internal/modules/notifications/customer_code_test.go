package notifications

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/domain/commerce/nativesource"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// A sign-in code letter is for the store's own customers: it is claimed once and sent through the store's
// provider without any connection row, and a letter naming another source claims nothing.
func TestCustomerCodeForTheStoresOwnCustomers(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	key, _ := sealedbox.GenerateKey()
	raw, _ := json.Marshal(email.Config{Provider: "resend", From: "shop@example.test", APIKey: "fixture"})
	sealed, _ := key.Public().Seal(raw)
	if _, err := db.Exec(ctx, `INSERT INTO notification_settings(sealed_config,verified_revision) VALUES($1,1)`, sealed); err != nil {
		t.Fatal(err)
	}
	var connections int
	if err := db.QueryRow(ctx, `SELECT (to_regclass('woo_connections') IS NOT NULL)::int`).Scan(&connections); err != nil || connections != 0 {
		t.Fatalf("the store must have no connection: %d %v", connections, err)
	}
	sender := &fakeSender{}
	s := New(Deps{DB: db, Key: key, Sender: sender})
	letter := domain.CustomerLetter{Store: store, Source: nativesource.ID(store), Delivery: uuid.New(), At: time.Now().Unix(), Email: "buyer@example.test", Code: "165283"}
	for range 2 {
		if err := s.CustomerCode(ctx, letter); err != nil {
			t.Fatal(err)
		}
	}
	if len(sender.sent) != 1 || sender.sent[0].To[0] != "buyer@example.test" || !strings.Contains(sender.sent[0].HTML, "165283") || sender.sent[0].From != "shop@example.test" {
		t.Fatalf("the letter is sent once: %+v", sender.sent)
	}
	var state string
	if err := db.QueryRow(ctx, `SELECT state FROM notification_deliveries WHERE event_id=$1`, letter.Delivery).Scan(&state); err != nil || state != "accepted" {
		t.Fatalf("receipt %q %v", state, err)
	}
	foreign := letter
	foreign.Source, foreign.Delivery = uuid.New(), uuid.New()
	if err := s.CustomerCode(ctx, foreign); err != nil || len(sender.sent) != 1 {
		t.Fatalf("a letter of another source was sent: %v", err)
	}
	var claimed int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM notification_deliveries WHERE event_id=$1`, foreign.Delivery).Scan(&claimed); err != nil || claimed != 0 {
		t.Fatalf("a letter of another source was claimed: %d %v", claimed, err)
	}
}

// The code email reads in the shopper's storefront language, subject included; without one it reads in the
// store's default language, and a merchant's saved text for a language wins over the built-in.
func TestCustomerCodeIsWrittenInTheShoppersLanguage(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	key, _ := sealedbox.GenerateKey()
	raw, _ := json.Marshal(email.Config{Provider: "resend", From: "shop@example.test", APIKey: "fixture"})
	sealed, _ := key.Public().Seal(raw)
	if _, err := db.Exec(ctx, `INSERT INTO notification_settings(sealed_config,verified_revision) VALUES($1,1)`, sealed); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO store_markets(markets) VALUES($1::jsonb) ON CONFLICT (singleton) DO UPDATE SET markets=excluded.markets`,
		`[{"id":"de","name":"Germany","primary":true,"active":true,"countries":["DE"],"currency":"EUR","languages":["de_DE","zh_CN","fr_FR"]}]`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO notification_template_texts(key,language,subject,html) VALUES('customer_code','fr','Code {{ code }}','<p>{{ code }}</p>')`); err != nil {
		t.Fatal(err)
	}
	sender := &fakeSender{}
	s := New(Deps{DB: db, Key: key, Sender: sender})
	for i, c := range []struct{ locale, subject string }{
		{"zh_CN", "是您在"},
		{"de_DE", "ist Ihr Anmeldecode für"},
		{"", "ist Ihr Anmeldecode für"},
		{"fr_FR", "Code 117277"},
	} {
		letter := domain.CustomerLetter{Store: store, Source: nativesource.ID(store), Delivery: uuid.New(), At: time.Now().Unix(), Email: "buyer@example.test", Code: "117277", Locale: c.locale}
		if err := s.CustomerCode(ctx, letter); err != nil {
			t.Fatal(err)
		}
		if len(sender.sent) != i+1 || !strings.Contains(sender.sent[i].Subject, c.subject) || !strings.Contains(sender.sent[i].Subject, "117277") {
			t.Fatalf("%q: %+v", c.locale, sender.sent)
		}
	}
}
