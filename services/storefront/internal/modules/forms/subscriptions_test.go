package forms

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/storefront/internal/storeapi"
	"testing"
)

func TestConfirmedEmailIdentityAndLaterCustomer(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	var confirm, leave string
	s := New(Deps{DB: roletest.Committed(t, db, "../../../../../db/roles/storefront.sql", "g6_sub_"), Host: func(context.Context, string) (uuid.UUID, error) { return store, nil }, ConfirmationSender: func(_ context.Context, id uuid.UUID, to, origin, c, l string) error {
		if id != store || to != "guest@example.test" || origin != "https://shop.test" {
			return errors.New("wrong confirmation destination")
		}
		confirm, leave = c, l
		return nil
	}})
	_, err := s.Subscribe(ctx, "shop.test", storeapi.Shopper{}, storeapi.SubscribeInput{Email: " GUEST@example.test ", Consent: true, Origin: "https://shop.test"})
	if err != nil {
		t.Fatal(err)
	}
	get := func(want bool) {
		t.Helper()
		v, err := s.AccountShopper(ctx, "Guest@Example.Test")
		if err != nil || v.Known != want {
			t.Fatal("subscription visibility", v, err)
		}
	}
	get(false)
	receipt, err := s.Subscription(ctx, "shop.test", storeapi.Shopper{}, storeapi.SubscriptionInput{Action: "confirm", Token: confirm})
	if err != nil || receipt.ID <= 0 {
		t.Fatal(receipt, err)
	}
	get(true)
	browser, err := s.BrowserShopper(ctx, store, receipt.BrowserToken)
	if err != nil || browser.SubscriptionID != receipt.ID {
		t.Fatal("verified guest", browser, err)
	}
	if _, err := s.Subscription(ctx, "shop.test", storeapi.Shopper{}, storeapi.SubscriptionInput{Action: "confirm", Token: confirm}); err == nil {
		t.Fatal("replayed token")
	}
	var linked *int64
	scan := func() {
		t.Helper()
		if err := db.QueryRow(ctx, "SELECT customer_id FROM marketing_subscriptions WHERE id=$1", receipt.ID).Scan(&linked); err != nil {
			t.Fatal(err)
		}
	}
	scan()
	if linked != nil {
		t.Fatal("guest became a customer")
	}
	if _, err = db.Exec(ctx, "INSERT INTO commerce.customers(id,email) VALUES(88,'Guest@EXAMPLE.test')"); err != nil {
		t.Fatal(err)
	}
	scan()
	if linked == nil || *linked != 88 {
		t.Fatal("missing backfill")
	}
	if _, err = s.Subscription(ctx, "shop.test", storeapi.Shopper{}, storeapi.SubscriptionInput{Action: "unsubscribe", Token: leave}); err != nil {
		t.Fatal(err)
	}
	get(false)
	browser, err = s.BrowserShopper(ctx, store, receipt.BrowserToken)
	if err != nil || browser.Known {
		t.Fatal("withdrawn browser")
	}
}

func TestConfirmationBindsAnExistingNativeCustomer(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, "INSERT INTO commerce.customers(id,email,accepts_marketing) VALUES(5,'Old@EXAMPLE.test',true)"); err != nil {
		t.Fatal(err)
	}
	var confirm, leave string
	svc := New(Deps{DB: db, Host: func(context.Context, string) (uuid.UUID, error) { return store, nil }, ConfirmationSender: func(_ context.Context, _ uuid.UUID, _, _, c, l string) error { confirm, leave = c, l; return nil }})
	_, err := svc.Subscribe(ctx, "shop.test", storeapi.Shopper{}, storeapi.SubscribeInput{Email: "old@example.test", Consent: true, Origin: "https://shop.test"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := svc.Subscription(ctx, "shop.test", storeapi.Shopper{}, storeapi.SubscriptionInput{Action: "confirm", Token: confirm})
	if err != nil {
		t.Fatal(err)
	}
	var linked int64
	if err := db.QueryRow(ctx, "SELECT customer_id FROM marketing_subscriptions WHERE id=$1", result.ID).Scan(&linked); err != nil || linked != 5 {
		t.Fatal("existing customer not linked", err)
	}
	_, err = svc.Subscription(ctx, "shop.test", storeapi.Shopper{}, storeapi.SubscriptionInput{Action: "unsubscribe", Token: leave})
	if err != nil {
		t.Fatal(err)
	}
	var allowed bool
	if err = db.QueryRow(ctx, "SELECT accepts_marketing FROM commerce.customers WHERE id=5").Scan(&allowed); err != nil || allowed {
		t.Fatal("legacy consent survives withdrawal", err)
	}
}
