package recovery

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

// Invoked by the isolated shopper while its temporary Storefront is still running.
func TestIssueIsolatedCheckoutLink(t *testing.T) {
	dir := os.Getenv("PW_CART_FIXTURE_DIR")
	if dir == "" {
		t.Skip("isolated checkout controller only")
	}
	email := os.Getenv("PW_CART_FIXTURE_EMAIL")
	if !regexp.MustCompile("^merqa-receipt-[0-9a-f]{32}@example[.]invalid$").MatchString(email) {
		t.Fatal("expected synthetic checkout email")
	}
	var site struct {
		Store uuid.UUID
		Host  string
		Port  string
	}
	raw, err := os.ReadFile(filepath.Join(dir, "ready"))
	if err != nil || json.Unmarshal(raw, &site) != nil {
		t.Fatal("missing Storefront fixture")
	}
	if site.Store == uuid.Nil || !regexp.MustCompile("^checkout-[a-f0-9-]{36}[.]localhost$").MatchString(site.Host) || !regexp.MustCompile("^[0-9]{1,5}$").MatchString(site.Port) {
		t.Fatal("invalid fixture host")
	}
	db := pgtest.Pool(t)
	ctx := t.Context()
	// Announce only the buyer's actual cart, through the normal projection trigger.
	tag, err := db.Exec(ctx, `UPDATE commerce.checkout_cart_commits c SET announced_change=c.change_id, announced_consent=c.consent_version, announced_at=c.abandon_at
		FROM commerce.recovery_generations g, domains d WHERE d.host=$1 AND g.source_id=c.source_id AND g.id=c.recovery_id AND g.email=$2 AND g.state='active'`, site.Host, email)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatal("expected one active original checkout")
	}
	s := New(Deps{StorefrontURL: func(context.Context, uuid.UUID) (string, error) { return "http://" + site.Host + ":" + site.Port, nil }})
	s.BindCommerce(db)
	page, err := s.List(ctx, site.Store, Query{Q: email, State: "abandoned"})
	if err != nil || len(page.Items) != 1 || page.Items[0].Email != email {
		t.Fatal("expected one abandoned original checkout")
	}
	e := page.Items[0]
	link, err := s.Issue(ctx, audit.Actor{StoreID: site.Store}, Mutation{ID: e.ID, ExpectedVersion: e.Version})
	if err != nil {
		t.Fatal("native issuance failed")
	}
	if err = os.WriteFile(filepath.Join(dir, "recovery-link"), []byte(link.URL), 0600); err != nil {
		t.Fatal(err)
	}
}
