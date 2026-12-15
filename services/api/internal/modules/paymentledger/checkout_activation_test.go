package paymentledger

import (
	"testing"

	"tabcommerce.io/platform/pgtest"
)

// A sealed OAuth grant is sufficient to service earlier receipts. Starting a
// new checkout also requires an explicit selection of this exact generation.
func TestCheckoutGrantRequiresExplicitGenerationSelection(t *testing.T) {
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	ctx := t.Context()
	for _, mode := range []string{"test", "live"} {
		_, err := db.Exec(ctx, `INSERT INTO commerce.payment_grants
			(provider,mode,generation,source,merchant,sealed)
			VALUES('stripe',$1,11,'bound-source','acct_merchant','credential')`, mode)
		if err != nil {
			t.Fatal(err)
		}
	}
	selected := func(want string) {
		t.Helper()
		var mode string
		if err := db.QueryRow(ctx, `SELECT coalesce(max(mode),'') FROM commerce.payment_grants
			WHERE checkout_selection='selected'`).Scan(&mode); err != nil || mode != want {
			t.Fatalf("selected mode = %q, want %q (err %v)", mode, want, err)
		}
	}
	set := func(mode, state string, wantOK bool) {
		t.Helper()
		_, err := db.Exec(ctx, `UPDATE commerce.payment_grants SET checkout_selection=$2
			WHERE mode=$1`, mode, state)
		if (err == nil) != wantOK {
			t.Fatalf("set %s to %s: %v", mode, state, err)
		}
	}
	selected("")
	set("test", "selected", true)
	selected("test")
	set("live", "selected", false)
	set("test", "disabled", true)
	selected("")
	set("live", "selected", true)
	selected("live")
	// The disabled generation is still authorized, so it can be chosen again
	// once the provider's one selection is free. It never reads as unchosen.
	set("test", "selected", false)
	set("live", "disabled", true)
	set("test", "selected", true)
	selected("test")
	set("test", "unselected", false)
	set("live", "unselected", false)
}
