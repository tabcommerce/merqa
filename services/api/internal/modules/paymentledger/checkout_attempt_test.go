package paymentledger

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/testdata/nativeorder"
	"tabcommerce.io/platform/pgtest"
)

func TestBeginCheckoutAtomicallyFreezesOriginalAndCommand(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	checkout, _ := nativeorder.Place(t, db, store, "USD", "10.99")
	a := CheckoutIntent{Store: store, Checkout: checkout, Revision: 2, Attempt: 1, Source: "original", Generation: 3,
		Quote: json.RawMessage(`{"currency":"USD","totals":{"total":"10.99"}}`), Inventory: json.RawMessage(`{"owner":6}`), Change: uuid.New(), AbandonAt: time.Now().UTC().Truncate(time.Microsecond).Add(15 * time.Minute),
		Provider: "stripe", Mode: "test", Merchant: "merchant", ConnectionGeneration: 1, Prepare: uuid.New()}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- BeginCheckout(t.Context(), db, a) }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	for _, change := range []func(*CheckoutIntent){func(a *CheckoutIntent) { a.Source = "replacement" }, func(a *CheckoutIntent) { a.Prepare = uuid.New() }, func(a *CheckoutIntent) { a.Inventory = json.RawMessage(`{"owner":7}`) }, func(a *CheckoutIntent) { a.Change = uuid.New() }} {
		b := a
		change(&b)
		if err := BeginCheckout(t.Context(), db, b); !errors.Is(err, ErrCheckoutConflict) {
			t.Fatalf("changed intent: %v", err)
		}
	}
	next := a
	next.Revision++
	next.Prepare = uuid.New()
	if err := BeginCheckout(t.Context(), db, next); !errors.Is(err, ErrCheckoutConflict) {
		t.Fatalf("new revision raced payable purchase: %v", err)
	}
	var n int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM commerce.checkout_commands`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("journal entries %d: %v", n, err)
	}
}

func TestBeginCheckoutWithUnavailableNamedStockIsConflict(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	checkout, _ := nativeorder.Place(t, db, store, "USD", "10.99")
	a := CheckoutIntent{Store: store, Checkout: checkout, Revision: 1, Attempt: 1, Source: "native", Generation: 1, Quote: json.RawMessage(`{}`), Inventory: json.RawMessage(`{"Shipments":[{"LocationID":22,"Lines":[{"OwnerID":77,"Quantity":1}]}]}`), Change: uuid.New(), Prepare: uuid.New(), AbandonAt: time.Now().Add(time.Hour), Provider: "stripe", Mode: "test", Merchant: "account", ConnectionGeneration: 1}
	if err := BeginCheckout(t.Context(), db, a); !errors.Is(err, ErrCheckoutConflict) {
		t.Fatal(err)
	}
}
