package externalapps

import (
	"strings"
	"testing"
	"time"

	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/platform/externalapp"
)

// Counterexamples of the independent review of 2026-12-12. Each one fails on
// 444c6ae50 and states the behavior the fix must reach. See
// docs/plan/2026-12-12-external-apps-landed-security-review.md.

func (f fixture) offer(t *testing.T, scopes string) {
	t.Helper()
	doc, err := externalapp.ParseManifest(clientID, []byte(strings.ReplaceAll(body(clientID), "orders.read", scopes)), integrations.OwnerScopes, false)
	if err != nil {
		t.Fatal(err)
	}
	f.fetch.cache[clientID] = &result{doc: doc, expires: time.Now().Add(time.Hour)}
}

// XS-01: a code approved before the owner reduced the scopes restores them.
func TestReviewScopeReductionOutlivesOlderCode(t *testing.T) {
	f := setup(t)
	f.offer(t, "products.read orders.read")
	f.request.Scope = "products.read orders.read"
	p := f.issue(t, f.grant(t))
	held := f.grant(t)
	app, err := f.Reduce(t.Context(), f.owner, p.StoreID, p.InstallationID, 1, []string{"products.read"})
	if err != nil || len(app.Scopes) != 1 {
		t.Fatal("reduction", err)
	}
	_, err = f.Token(t.Context(), held)
	var scopes []string
	if e := f.db.QueryRow(t.Context(), "SELECT scopes FROM external_apps").Scan(&scopes); e != nil {
		t.Fatal(e)
	}
	if len(scopes) != 1 || scopes[0] != "products.read" {
		t.Fatalf("a code older than the reduction restored %v (exchange error: %v)", scopes, err)
	}
}

// XS-01: the owner's last decision is the narrow one, but the app picks the order.
func TestReviewLatestConsentWins(t *testing.T) {
	f := setup(t)
	f.offer(t, "products.read orders.read")
	f.request.Scope = "products.read orders.read"
	broad := f.grant(t)
	f.request.Scope = "products.read"
	narrow := f.grant(t)
	if p := f.issue(t, narrow); p.Scope != "products.read" {
		t.Fatal(p.Scope)
	}
	p, err := f.Token(t.Context(), broad)
	if err == nil {
		t.Fatalf("an older consent replaced the latest one: %q", p.Scope)
	}
}
