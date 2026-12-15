package forms

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/storefront/internal/storeapi"
)

func TestUnmatchedWithdrawalReceiptAndNotifications(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	ctx := storeapi.WithChallenge(t.Context(), storeapi.ChallengeVerified)
	enabled := true
	dir := data.MarketDirectory{Markets: []data.Market{{ID: "de", Primary: true, WithdrawalEnabled: &enabled, Paths: []data.MarketPath{{Locale: "de_DE"}}}}}
	s := New(Deps{DB: roletest.Committed(t, db, "../../../../../db/roles/storefront.sql", "withdrawal_"), WithdrawalKey: []byte("test-secret"), Host: func(context.Context, string) (uuid.UUID, error) { return store, nil }, Markets: func(context.Context, uuid.UUID) (*data.MarketDirectory, error) { return &dir, nil }})
	in := storeapi.WithdrawalInput{Key: uuid.NewString(), WithdrawalStatement: storeapi.WithdrawalStatement{Name: "Buyer", Email: "buyer@example.test", OrderReference: "Unknown"}}
	call := func(confirm bool) (storeapi.WithdrawalResult, error) {
		return s.Withdrawal(ctx, "shop.test", "", "", storeapi.Shopper{IP: "127.0.0.1"}, confirm, in)
	}
	review, err := call(false)
	if err != nil {
		t.Fatal(err)
	}
	in.Confirmation = review.Confirmation
	if _, err := s.Withdrawal(t.Context(), "shop.test", "", "", storeapi.Shopper{IP: "127.0.0.1"}, true, in); err == nil {
		t.Fatal("confirmation accepted without form verification")
	}
	confirmed, err := call(true)
	if err != nil || confirmed.ReceivedAt == "" {
		t.Fatal(confirmed, err)
	}
	replay, err := call(true)
	if err != nil || replay != confirmed {
		t.Fatal(replay, err)
	}
	var customer, merchant string
	if err := db.QueryRow(ctx, "SELECT customer_event::text,merchant_event::text FROM commerce.withdrawal_receipts WHERE NOT matched").Scan(&customer, &merchant); err != nil {
		t.Fatal(err)
	}
	events, err := eventbus.Messages(ctx, db, eventbus.Topic, []string{customer, merchant})
	if err != nil || len(events) != 2 {
		t.Fatal(len(events), err)
	}
	in.Part = "Changed"
	if _, err = call(true); err == nil {
		t.Fatal("altered statement was accepted")
	}

	if _, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,number,billing_address) VALUES(9,'N9','{"email":"buyer@example.test"}')`); err != nil {
		t.Fatal(err)
	}
	in.Key, in.OrderReference = uuid.NewString(), "N9"
	review, err = call(false)
	if err != nil {
		t.Fatal(err)
	}
	in.Confirmation = review.Confirmation
	if _, err := call(true); err != nil {
		t.Fatal(err)
	}
	var order int64
	if err := db.QueryRow(ctx, "SELECT order_id FROM commerce.withdrawal_receipts WHERE matched").Scan(&order); err != nil || order != 9 {
		t.Fatal(order, err)
	}
}
