package notifications

import (
	"encoding/json"
	"testing"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

// Mail reads the store's primary domain when it is rendered (custom-domains.md "Primary domain"):
// after a switch, the shop link of an order mail, the links of review mail and the storefront
// origin events are published with all name the new primary, and the old one after switching back.
func TestMailLinksFollowThePrimaryDomain(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `INSERT INTO domains(host,kind) VALUES('shop.merqa.test','platform'),('www.brand.test','custom')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,number,currency,price_decimals,locale,billing_address,subtotal_amount,total_amount)
		VALUES(9,'9','EUR',2,'en_US','{"email":"buyer@example.test"}',10,10)`); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(db)
	check := func(host string, custom bool) {
		t.Helper()
		row, err := q.NativeNotificationOrder(ctx, 9)
		if err != nil {
			t.Fatal(err)
		}
		var vars struct {
			Shop struct {
				URL string `json:"url"`
			} `json:"shop"`
		}
		if err = json.Unmarshal(row.Vars, &vars); err != nil || vars.Shop.URL != "https://"+host {
			t.Errorf("order mail shop.url %q, %v; want https://%s", vars.Shop.URL, err, host)
		}
		if d, err := q.EventDestination(ctx); err != nil || d.Platform != "shop.merqa.test" || d.PrimaryHost != host || d.PrimaryCustom != custom {
			t.Errorf("event destination %+v, %v", d, err)
		}
		if r, err := q.ReviewStoreHost(ctx); err != nil || r.Host != host {
			t.Errorf("review host %q, %v", r.Host, err)
		}
	}
	primary := func(host string) {
		t.Helper()
		for _, statement := range []string{`UPDATE domains SET is_primary=false WHERE is_primary`, `UPDATE domains SET is_primary=true WHERE host='` + host + `'`} {
			if _, err := db.Exec(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
	}
	check("shop.merqa.test", false)
	primary("www.brand.test")
	check("www.brand.test", true)
	primary("shop.merqa.test")
	check("shop.merqa.test", false)
}
