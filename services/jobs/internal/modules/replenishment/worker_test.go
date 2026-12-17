package replenishment

import (
	"strings"
	"testing"
	"time"

	domain "tabcommerce.io/domain/commerce/replenishment"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

func TestRenewalRequiresNoticeAndCeilings(t *testing.T) {
	cap := sqlc.CommerceRecurringAuthorization{UnitCap: 3599, ShippingCap: 200, TotalCap: 4000}
	q := domain.Quote{Unit: 3300, Shipping: 100, Tax: 10, Total: 3410, Currency: "USD"}
	for _, tc := range []struct {
		change func(*domain.Quote)
		reason string
	}{
		{func(p *domain.Quote) { p.Unit--; p.Total-- }, ""},
		{func(p *domain.Quote) { p.Total++ }, "quote_changed"},
		{func(p *domain.Quote) { p.Shipping++; p.Unit-- }, "quote_changed"},
		{func(p *domain.Quote) { p.Shipping = 201 }, "cap_exceeded"},
		{func(p *domain.Quote) { p.Tax++ }, "quote_changed"},
		{func(p *domain.Quote) { p.Currency = "CAD" }, "cap_exceeded"},
	} {
		p := q
		tc.change(&p)
		if got := reject(p, cap, &q); got != tc.reason {
			t.Fatalf("%+v: %q, want %q", p, got, tc.reason)
		}
	}
}

func TestOriginalHourAfterDSTGap(t *testing.T) {
	c := sqlc.CommercePurchaseContract{Timezone: "America/New_York", Weeks: 4}
	c.LocalTime.Microseconds = int64((2*time.Hour + 30*time.Minute) / time.Microsecond)
	at, err := following(c, time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC))
	if err != nil || !at.Equal(time.Date(2026, 4, 5, 6, 30, 0, 0, time.UTC)) {
		t.Fatal(at, err)
	}
}

func TestPurchaseMailShowsOnlyCustomerInformation(t *testing.T) {
	n := Notice{Host: "example.test", To: "customer@example.test", Item: "Food <b>large</b>", Destination: "Portland, US", Quantity: 1, Quote: domain.Quote{Unit: 3599, Shipping: 120, Tax: 30, Total: 3749, Currency: "USD"}, Due: time.Date(2027, 2, 3, 9, 0, 0, 0, time.UTC)}
	msg, err := n.Message("reorders@example.test")
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"Food &lt;b&gt;large&lt;/b&gt;", "Portland, US", "3 Feb 2027", "$35.99", "$1.20", "$0.30", "$37.49", "https://example.test/account"} {
		if !strings.Contains(msg.HTML, part) {
			t.Fatal(part, msg.HTML)
		}
	}
	n.Host = "shop.example.org@evil.test"
	if _, err := n.Message("reorders@example.test"); err == nil {
		t.Fatal("accepted redirect host")
	}
	n.Host = "example.test"
	n.Kind = "attention"
	n.Reason = "private note 123"
	msg, err = n.Message("reorders@example.test")
	if err != nil || strings.Contains(msg.HTML, n.Reason) {
		t.Fatal("private reason leaked", err)
	}
}
