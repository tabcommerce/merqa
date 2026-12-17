package cart

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/domain/commerce/catalogstock"
	"tabcommerce.io/domain/commerce/inventory"
	"tabcommerce.io/domain/commerce/replenishment"
	"tabcommerce.io/domain/commerce/shipping"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

func TestPurchaseUnit(t *testing.T) {
	for _, c := range []struct{ regular, sale, discount, want int64 }{
		{1200, 1100, 1000, 1080}, {1200, 800, 1000, 800}, {105, 105, 1000, 95}, {1, 1, 9999, 0}, {0, 1000, 0, 0}, {1000, 1000, -1, 0}, {1 << 60, 100, 2000, 0},
	} {
		if got := purchaseUnit(c.regular, c.sale, c.discount); got != c.want {
			t.Errorf("purchaseUnit(%+v) = %d", c, got)
		}
	}
}

func TestPurchasePlanCannotSubstituteOrSplit(t *testing.T) {
	plan := PurchasePlan{ProductID: 10, VariantID: 12, Currency: "USD", ShippingMethod: shippingMethod + "1"}
	good := func() *quote {
		q := &quote{routed: true, plan: []inventory.Shipment{{LocationID: 1, Lines: []inventory.ShipmentLine{{OwnerID: 12, Quantity: 2}}}}, delivery: &shipping.NativeQuote{OptionID: 1}, lines: []priced{{line: line{ID: 12, Quantity: 2}, row: catalogstock.CartProductsRow{ProductID: 10, VariantID: 12}, owner: 12, unit: 900}}, total: 1800}
		q.market.Money.Currency = "USD"
		q.state.Method = plan.ShippingMethod
		return q
	}
	if err := validatePurchaseQuote(good(), plan, 2); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*quote){
		"variant":    func(q *quote) { q.lines[0].row.VariantID++ },
		"product":    func(q *quote) { q.lines[0].row.ProductID++ },
		"reduced":    func(q *quote) { q.lines[0].Quantity-- },
		"mixed cart": func(q *quote) { q.lines = append(q.lines, q.lines[0]) },
		"split":      func(q *quote) { q.plan = append(q.plan, inventory.Shipment{LocationID: 2}) },
		"untracked":  func(q *quote) { q.lines[0].owner = 0 },
		"backorder":  func(q *quote) { q.lines[0].row.Backorders = "yes" },
		"virtual":    func(q *quote) { q.lines[0].row.Virtual = true },
		"delivery":   func(q *quote) { q.state.Method = shippingMethod + "2" },
		"pickup":     func(q *quote) { q.delivery.PickupCarriers = []string{"carrier"} },
		"currency":   func(q *quote) { q.market.Money.Currency = "EUR" },
		"discount":   func(q *quote) { q.promos = []granted{{}} },
	} {
		q := good()
		change(q)
		if !errors.Is(validatePurchaseQuote(q, plan, 2), errPurchaseUnavailable) {
			t.Errorf("accepted %s", name)
		}
	}
	q := good()
	q.routed = false
	if !errors.Is(validatePurchaseQuote(q, plan, 2), replenishment.ErrStock) {
		t.Error("missing stock was not reported")
	}
}

func TestPurchaseAddressAndCardConsent(t *testing.T) {
	address := map[string]string{"first_name": "Ada", "last_name": "Lovelace", "address_1": "1 Main St", "city": "Austin", "state": "TX", "postcode": "73301", "country": "us"}
	out, err := purchaseAddress(address)
	if err != nil || out["country"] != "US" {
		t.Fatal(err)
	}
	address["email"] = "different@example.test"
	if _, err := purchaseAddress(address); err == nil {
		t.Error("accepted client billing email")
	}
	delete(address, "email")
	address["postcode"] = "invalid"
	if _, err := purchaseAddress(address); err == nil {
		t.Error("accepted invalid postal code")
	}
	for _, zone := range []string{"", "Local", "unknown/timezone"} {
		if _, err := purchaseZone(zone); err == nil {
			t.Errorf("accepted zone %q", zone)
		}
	}
	svc := New(Deps{Host: func(context.Context, string) (uuid.UUID, error) { return uuid.New(), nil }, Customer: func(context.Context, uuid.UUID, string) (Customer, error) {
		return Customer{ID: 1, Email: "a@example.test"}, nil
	}})
	for _, in := range []PurchaseCard{{Version: 1, PaymentMethod: "pm_test"}, {Version: 1, PaymentMethod: "raw", AcceptRecurring: true}, {PaymentMethod: "pm_test", AcceptRecurring: true}} {
		if _, err := svc.ReplacePurchaseCard(t.Context(), Visit{Customer: "session"}, uuid.New(), in); !errors.Is(err, errPurchaseInvalid) {
			t.Errorf("card request reached payments: %v", err)
		}
	}
}

func TestPurchaseChangeCannotBypassReview(t *testing.T) {
	now := time.Date(2026, 3, 1, 13, 0, 0, 0, time.UTC)
	c := sqlc.CommercePurchaseContract{Status: "paused", Timezone: "America/New_York", Version: 3, Weeks: 4, LocalTime: pgtype.Time{Microseconds: 9 * 60 * 60 * 1000000, Valid: true}}
	for _, reason := range []string{"dispute", "fraud", "manual_review", "payment_unknown", "authentication_required", "payment_declined"} {
		c.BlockReason = reason
		if _, err := purchaseChange(&c, PurchaseAction{Action: "resume", Date: "2026-03-08", Version: 3}, now); !errors.Is(err, errPurchaseUnavailable) {
			t.Fatalf("unblocked %q", reason)
		}
	}
	c.BlockReason = "choose_new_date"
	if _, err := purchaseChange(&c, PurchaseAction{Action: "resume", Date: "2026-03-08", Version: 3}, now); err != nil || c.NextDueAt.Time.Hour() != 13 {
		t.Fatalf("resume across DST %v, %v", c.NextDueAt, err)
	}
	if _, err := purchaseChange(&c, PurchaseAction{Action: "frequency", Weeks: 6, Date: "2026-03-02", Version: 3}, now); !errors.Is(err, errPurchaseInvalid) {
		t.Fatal("accepted a shortened notice", err)
	}
}

func TestPurchaseChangeRequiresNewConsent(t *testing.T) {
	now := time.Date(2026, 3, 1, 13, 0, 0, 0, time.UTC)
	c := sqlc.CommercePurchaseContract{Status: "paused", Timezone: "UTC", Version: 5, Weeks: 4, LocalTime: pgtype.Time{Valid: true}}
	for _, reason := range []string{"quote_changed", "cap_exceeded"} {
		c.BlockReason = reason
		if _, err := purchaseChange(&c, PurchaseAction{Action: "resume", Version: 5, Date: "2026-03-10"}, now); !errors.Is(err, errPurchaseChanged) {
			t.Fatal("resumed a price block", err)
		}
	}
	cap := sqlc.CommerceRecurringAuthorization{UnitCap: 1100, ShippingCap: 500, TotalCap: 2000}
	notice := []byte(`{"currency":"USD","unit":900,"shipping":100,"tax":50,"total":1050}`)
	a := replenishment.Quote{Currency: "USD", Unit: 900, Shipping: 100, Tax: 50, Total: 1050}
	if requiresPurchaseConsent(a, cap, notice) {
		t.Fatal("unchanged quote refused")
	}
	a.Unit++
	if !requiresPurchaseConsent(a, cap, notice) {
		t.Fatal("unit rose above notice but under original cap")
	}
	a.Unit--
	a.Tax++
	if !requiresPurchaseConsent(a, cap, notice) {
		t.Fatal("tax rose above notice")
	}
	if !requiresPurchaseConsent(a, cap, []byte("{")) {
		t.Fatal("accepted an unreadable notice")
	}
}
