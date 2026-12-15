package initcmd

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/storeidentity"
	"tabcommerce.io/starter"
)

func TestStoreInitIsIdempotent(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	id := pgtest.Store(t, db)
	var out bytes.Buffer
	args := []string{"--name", "First", "--country", "DE"}
	for i, want := range []string{
		"{\"changed\":[\"name\",\"country\"],\"unchanged\":[]}\n",
		"{\"changed\":[],\"unchanged\":[\"name\",\"country\"]}\n",
		"{\"changed\":[\"name\"],\"unchanged\":[]}\n",
	} {
		if i == 2 {
			args = []string{"--name", "Second"}
		}
		out.Reset()
		if err := Run(t.Context(), db, id.String(), args, &out); err != nil || out.String() != want {
			t.Fatalf("run %d: %s %v", i, &out, err)
		}
	}
	var country string
	if err := db.QueryRow(t.Context(), "SELECT base_country FROM commerce.store_settings").Scan(&country); err != nil || country != "DE" {
		t.Fatal(country, err)
	}
}

func TestStoreInitRefusesIdentityMismatch(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	var out bytes.Buffer
	err := Run(t.Context(), db, uuid.NewString(), []string{"--name", "wrong"}, &out)
	if !errors.Is(err, storeidentity.ErrIdentity) || out.Len() != 0 {
		t.Fatal(err, out.String())
	}
	var name string
	if err := db.QueryRow(t.Context(), "SELECT name FROM stores").Scan(&name); err != nil || name != "test" {
		t.Fatal(name, err)
	}
}

func TestThemePinOnlyAcceptsBundledRelease(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	id := pgtest.Store(t, db)
	var out bytes.Buffer
	args := []string{"--theme-version", starter.Version}
	if err := Run(t.Context(), db, id.String(), args, &out); err != nil || !strings.Contains(out.String(), `"changed":["theme_version"]`) {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	if err := Run(t.Context(), db, id.String(), args, &out); err != nil || !strings.Contains(out.String(), `"unchanged":["theme_version"]`) {
		t.Fatal(out.String(), err)
	}
	if err := Run(t.Context(), db, id.String(), []string{"--theme-version", "unavailable"}, &out); !errors.Is(err, storeidentity.ErrArgument) {
		t.Fatal(err)
	}
}

// R2-1: store init named the currency and left the decimal places empty, which stopped the product feed.
// Init writes the ISO 4217 places of the currency, and the default market it seeds carries the same.
func TestStoreInitWritesCurrencyDecimals(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	id := pgtest.Store(t, db)
	var out bytes.Buffer
	for _, c := range []struct {
		currency string
		want     int
	}{{"EUR", 2}, {"JPY", 0}, {"KWD", 3}, {"USD", 2}} {
		if err := Run(t.Context(), db, id.String(), []string{"--currency", c.currency, "--country", "DE", "--locale", "de_DE"}, &out); err != nil {
			t.Fatal(c.currency, err)
		}
		var currency string
		var settings, market *int
		if err := db.QueryRow(t.Context(), `SELECT s.currency, s.price_decimals,
			(SELECT (jsonb_path_query_first(m.markets, '$[*] ? (@.primary == true)')->>'currency_decimals')::int FROM store_markets m)
			FROM commerce.store_settings s`).Scan(&currency, &settings, &market); err != nil {
			t.Fatal(err)
		}
		if currency != c.currency || settings == nil || *settings != c.want || market == nil || *market != c.want {
			t.Fatalf("%s: settings %v, market %v, want %d", currency, settings, market, c.want)
		}
	}
	// A run that names no currency leaves the places the owner may have chosen since.
	if _, err := db.Exec(t.Context(), `UPDATE commerce.store_settings SET price_decimals=3`); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), db, id.String(), []string{"--name", "Later"}, &out); err != nil {
		t.Fatal(err)
	}
	var kept int
	if err := db.QueryRow(t.Context(), `SELECT price_decimals FROM commerce.store_settings`).Scan(&kept); err != nil || kept != 3 {
		t.Fatal(kept, err)
	}
}

// Host provisioning (host-sso.md): the merchant's account and the control plane's key are set
// with the other settings or alone, and a second run reports them unchanged.
func TestStoreInitProvisionsHostSignIn(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	id := pgtest.Store(t, db)
	key := "MCowBQYDK2VwAyEAGb9ECWmEzf6FQbrBZ9w7lshQhqowtrbLDFw4rXAxZuE" // not a raw key: 44 bytes of SPKI
	var out bytes.Buffer
	if err := Run(t.Context(), db, id.String(), []string{"--name", "Refused", "--host-sso-public-key", key}, &out); !errors.Is(err, storeidentity.ErrArgument) || out.Len() != 0 {
		t.Fatal(err, out.String())
	}
	if err := Run(t.Context(), db, id.String(), []string{"--owner-email", "not an address"}, &out); !errors.Is(err, storeidentity.ErrArgument) {
		t.Fatal(err)
	}
	// A refused run changed nothing, the store's name included.
	var name string
	var rows int
	if err := db.QueryRow(t.Context(), "SELECT name, (SELECT count(*) FROM users) + (SELECT count(*) FROM host_sso_keys) FROM stores").Scan(&name, &rows); err != nil || name != "test" || rows != 0 {
		t.Fatal(name, rows, err)
	}

	key = "Gb9ECWmEzf6FQbrBZ9w7lshQhqowtrbLDFw4rXAxZuE="
	args := []string{"--name", "Shop", "--owner-email", "Merchant@Example.test", "--host-sso-public-key", key}
	for i, want := range []string{
		"{\"changed\":[\"name\",\"owner_email\",\"host_sso_public_key\"],\"unchanged\":[]}\n",
		"{\"changed\":[],\"unchanged\":[\"name\",\"owner_email\",\"host_sso_public_key\"]}\n",
		"{\"changed\":[],\"unchanged\":[\"owner_email\"]}\n",
		"{\"changed\":[\"host_sso_public_key\"],\"unchanged\":[]}\n",
		"{\"changed\":[],\"unchanged\":[\"host_sso_public_key\"]}\n",
	} {
		switch i {
		case 2:
			args = []string{"--owner-email", "merchant@example.test"}
		case 3:
			// An empty key turns Host sign-in off: the store left Merqa Host.
			args = []string{"--host-sso-public-key", ""}
		}
		out.Reset()
		if err := Run(t.Context(), db, id.String(), args, &out); err != nil || out.String() != want {
			t.Fatalf("run %d: %s %v", i, &out, err)
		}
	}
	var email, hash string
	var verified bool
	if err := db.QueryRow(t.Context(), "SELECT email, password_hash, email_verified_at IS NOT NULL, (SELECT count(*) FROM users) + (SELECT count(*) FROM host_sso_keys) + (SELECT count(*) FROM memberships) FROM users").Scan(&email, &hash, &verified, &rows); err != nil || email != "merchant@example.test" || hash != "" || !verified || rows != 1 {
		t.Fatal(email, hash, verified, rows, err)
	}

	// The store has its owner: another address is refused, with the exit status of invalid input.
	if _, err := db.Exec(t.Context(), "INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM users"); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Run(t.Context(), db, id.String(), []string{"--owner-email", "someone@example.test"}, &out); !errors.Is(err, storeidentity.ErrArgument) || out.Len() != 0 {
		t.Fatal(err, out.String())
	}
}
