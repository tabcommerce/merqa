package paymentledger

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// Disabling checkout is the owner's switch, not the end of the authorization:
// the same generation of the same account can be selected again while its
// grant is live. A revoked generation stays off for good.
func TestDisabledCheckoutGenerationCanBeSelectedAgainUntilRevoked(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	k, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	g := Grants{DB: db, Key: k}
	source := hex.EncodeToString(nativesource.OriginKey(store))
	enroll := func(generation int64) payments.Merchant {
		t.Helper()
		m := payments.Merchant{Store: store.String(), Provider: "stripe", Mode: "test", Source: source, Generation: generation, Account: "acct_original"}
		if err := g.claimEnrollment(ctx, m); err != nil {
			t.Fatal(err)
		}
		if err := g.Save(ctx, payments.Grant{Merchant: m, Credential: "rk_test_original"}, time.Time{}); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := enroll(41)
	svc := NewEnrollment(g, pub, func(string, string) EnrollmentProvider { return nil })
	signed := func(m payments.Merchant, op, key string) (EnrollmentResult, error) {
		t.Helper()
		c := EnrollmentCommand{Store: store, Owner: uuid.New(), Source: m.Source, Session: strings.Repeat("a", 64), Provider: m.Provider, Mode: m.Mode,
			Account: m.Account, Generation: strconv.FormatInt(m.Generation, 10), CheckoutKey: key}
		raw, _ := json.Marshal(enrollmentIntent{enrollmentAudience + op, time.Now().Unix(), c})
		return svc.Signed(ctx, op, raw, ed25519.Sign(priv, raw))
	}
	want := func(m payments.Merchant, op, key, selection string) {
		t.Helper()
		v, err := signed(m, op, key)
		if err != nil || !v.Active || v.CheckoutSelection != selection {
			t.Fatalf("%s: selection %q active %v, want %q (err %v)", op, v.CheckoutSelection, v.Active, selection, err)
		}
	}
	// What the storefront offers and what a charge is admitted under.
	tender := func(wantKey string) {
		t.Helper()
		var key string
		var admitted bool
		if err := db.QueryRow(ctx, `SELECT coalesce(commerce.checkout_public_tenders()->0->>'key',''),
			commerce.checkout_session_payment($1,'stripe')->'grant'->>'connection_generation' IS NOT NULL`, uuid.New()).Scan(&key, &admitted); err != nil {
			t.Fatal(err)
		}
		if key != wantKey || admitted != (wantKey != "") {
			t.Fatalf("checkout tender key %q admitted %v, want %q", key, admitted, wantKey)
		}
	}
	tender("")
	want(m, "activate", "pk_test_first", "selected")
	tender("pk_test_first")
	want(m, "disable", "", "disabled")
	tender("")
	want(m, "disable", "", "disabled")
	// A replayed disable changes nothing; the owner's activation turns checkout back on.
	want(m, "activate", "pk_test_second", "selected")
	tender("pk_test_second")
	want(m, "activate", "pk_test_second", "selected")
	tender("pk_test_second")
	// Stripe checkout cannot be selected without the key the browser loads.
	want(m, "disable", "", "disabled")
	if _, err := signed(m, "activate", ""); !errors.Is(err, ErrAdminDenied) {
		t.Fatalf("activation without a publishable key: %v", err)
	}
	tender("")

	// One selected generation per provider: a disabled one cannot be selected over another.
	other := enroll(42)
	want(other, "activate", "pk_test_other", "selected")
	if v, err := signed(m, "activate", "pk_test_first"); !errors.Is(err, ErrAdminDenied) {
		t.Fatalf("selected a second generation: %+v %v", v, err)
	}
	tender("pk_test_other")
	want(other, "disable", "", "disabled")
	want(m, "activate", "pk_test_first", "selected")
	tender("pk_test_first")

	// Revocation ends the generation. Neither the owner command nor a direct
	// write can select it again, and the tombstone keeps why it ended.
	if _, err := signed(m, "revoke", ""); err != nil {
		t.Fatal(err)
	}
	tender("")
	if v, err := signed(m, "activate", "pk_test_first"); !errors.Is(err, ErrAdminDenied) {
		t.Fatalf("revoked generation activated: %+v %v", v, err)
	}
	if v, err := signed(m, "status", ""); err != nil || v.Active || v.Ended != "owner_revoked" || v.CheckoutSelection != "disabled" {
		t.Fatalf("revoked status %+v %v", v, err)
	}
	// A write that keeps the generation ended is forced back to disabled; one
	// that tries to clear the ending or forget the choice is refused.
	for _, state := range []string{"selected", "unselected"} {
		if _, err := db.Exec(ctx, `UPDATE commerce.payment_grants SET checkout_selection=$1 WHERE generation=41`, state); err != nil {
			t.Fatal(err)
		}
	}
	for _, write := range []string{
		`UPDATE commerce.payment_grants SET checkout_selection='selected',ended=NULL,sealed='replayed' WHERE generation=41`,
		`UPDATE commerce.payment_grants SET checkout_selection='unselected' WHERE generation=42`,
	} {
		if _, err := db.Exec(ctx, write); err == nil {
			t.Fatalf("accepted %s", write)
		}
	}
	var states string
	if err := db.QueryRow(ctx, `SELECT string_agg(generation||':'||checkout_selection||':'||coalesce(ended,'live'),',' ORDER BY generation)
		FROM commerce.payment_grants`).Scan(&states); err != nil || states != "41:disabled:owner_revoked,42:disabled:live" {
		t.Fatalf("grant states %q (err %v)", states, err)
	}
	tender("")
}
