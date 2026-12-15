package cart

import (
	"context"
	"strconv"
	"testing"
	"time"

	labels "tabcommerce.io/platform/shippinglabels"
)

type pointFixture struct{}

func (pointFixture) PickupConnected(context.Context) (bool, error) { return true, nil }
func (pointFixture) SearchPickupPoints(_ context.Context, r labels.Search) ([]labels.Point, error) {
	return []labels.Point{fixturePoint()}, r.Validate()
}
func (pointFixture) CheckPickupPoint(_ context.Context, r labels.Search) (labels.Point, error) {
	return fixturePoint(), r.Validate()
}
func fixturePoint() labels.Point {
	return labels.Point{ID: "42", Name: "Parcel shop", Carrier: "dhl", Type: "shop", Country: "US", Postcode: "73301", City: "Austin", Street: "Main", PostNumber: "none"}
}
func TestCheckoutWithoutPickupProvider(t *testing.T) {
	s := newShop(t)
	option := s.FlatShipping("us", "Parcel shop", "1")
	s.Exec("UPDATE shipping_options SET delivery='pickup_point',carriers=ARRAY['dhl'] WHERE id=$1", option)
	_, token := s.add(t, "", s.Product("Bag", "bag", "10"), 1)
	s.addressed(t, token)
	v := s.visit(token)
	v.Pickup = true
	ctx := t.Context()
	c, _, err := s.svc.Checkout(ctx, v)
	if err != nil || len(c.ShippingPackages) != 1 {
		t.Fatalf("checkout: %v, %v", c, err)
	}
	rate := shippingMethod + strconv.FormatInt(option, 10)
	rates := c.ShippingPackages[0].Rates
	if len(rates) != 1 || rates[0].Pickup != nil || rates[0].RateID == rate {
		t.Fatalf("expected address delivery only: %v", rates)
	}
	if _, err := s.svc.SearchPickupPoints(ctx, v, rate, "73301", "Austin"); refused(err) != "pickup_rate_unavailable" {
		t.Fatalf("search: %v", err)
	}
	if _, _, err := s.svc.SelectPickupPoint(ctx, v, "0", rate, "42", ""); refused(err) != "pickup_rate_unavailable" {
		t.Fatalf("selection: %v", err)
	}
	if _, err = s.submit(t, v, c.Cart.Total, "cod"); err != nil {
		t.Fatalf("address checkout: %v", err)
	}
}

func TestNativePickupCheckout(t *testing.T) {
	s := newShop(t)
	s.Exec("UPDATE shipping_options SET delivery='pickup_point', carriers=ARRAY['dhl']")
	s.svc.SetPickup(pointFixture{})
	_, token := s.add(t, "", s.Product("Bag", "bag", "10"), 1)
	s.addressed(t, token)
	v := s.visit(token)
	v.Pickup = true
	ctx := t.Context()
	c, _, e := s.svc.Checkout(ctx, v)
	if e != nil || len(c.ShippingPackages[0].Rates) != 1 {
		t.Fatalf("pickup rates %v %v", c, e)
	}
	rate := c.ShippingPackages[0].Rates[0]
	if rate.Pickup == nil {
		t.Fatal("missing picker")
	}
	if _, err := s.submit(t, v, c.Cart.Total, "cod"); refused(err) != "pickup_point_required" {
		t.Fatal(err)
	}
	found, e := s.svc.SearchPickupPoints(ctx, v, rate.RateID, "73301", "Austin")
	if e != nil || len(found.Points) != 1 {
		t.Fatal(found, e)
	}
	c, _, e = s.svc.SelectPickupPoint(ctx, v, "0", rate.RateID, "42", "")
	if e != nil || c.ShippingPackages[0].Rates[0].Pickup.Point.ID != "42" {
		t.Fatal(c, e)
	}
	if _, e = s.submit(t, v, c.Cart.Total, "cod"); e != nil {
		t.Fatal(e)
	}
	var id, street, recipient string
	if e = s.DB.QueryRow(ctx, "SELECT pickup_point->>'id',shipping_address->>'address_1',pickup_point->'recipient'->>'address_1' FROM commerce.orders").Scan(&id, &street, &recipient); e != nil || id != "42" || street != "Main" || recipient != "1 Main St" {
		t.Fatal(id, street, recipient, e)
	}
}

func TestNativePickupRechecksPlacement(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		mutate     func(shop, *Visit)
	}{
		{"expired", "pickup_point_required", func(s shop, _ *Visit) {
			now := s.svc.now().Add(31 * time.Minute)
			s.svc.deps.Now = func() time.Time { return now }
		}},
		{"carrier removed", "pickup_point_required", func(s shop, _ *Visit) {
			s.Exec("UPDATE shipping_options SET carriers=ARRAY['dpd'] WHERE delivery='pickup_point'")
		}},
		{"weight changed", "pickup_point_required", func(s shop, _ *Visit) { s.Exec("UPDATE commerce.products SET weight=1.5") }},
		{"option became address delivery", "cart_changed", func(s shop, _ *Visit) {
			s.Exec("UPDATE shipping_options SET delivery='address',carriers='{}' WHERE delivery='pickup_point'")
		}},
		{"rate disabled", "cart_changed", func(s shop, _ *Visit) {
			s.Exec("UPDATE shipping_options SET enabled=false WHERE delivery='pickup_point'")
		}},
		{"provider removed", "cart_changed", func(s shop, _ *Visit) { s.svc.SetPickup(nil) }},
		{"client lost picker", "cart_changed", func(s shop, v *Visit) { v.Pickup = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newShop(t)
			option := s.FlatShipping("us", "Pickup", "5")
			s.Exec("UPDATE shipping_options SET delivery='pickup_point',carriers=ARRAY['dhl'] WHERE id=$1", option)
			s.svc.SetPickup(pointFixture{})
			_, token := s.add(t, "", s.Product("Bag", "bag", "10"), 1)
			total := s.addressed(t, token).Cart.Total
			v := s.visit(token)
			v.Pickup = true
			rate := shippingMethod + strconv.FormatInt(option, 10)
			if _, _, e := s.svc.SelectPickupPoint(t.Context(), v, "0", rate, "other", ""); refused(e) != "pickup_point_unavailable" {
				t.Fatalf("foreign id: %v", e)
			}
			if _, _, e := s.svc.SelectPickupPoint(t.Context(), v, "0", rate, "42", ""); e != nil {
				t.Fatal(e)
			}
			tc.mutate(s, &v)
			if _, e := s.submit(t, v, total, "cod"); refused(e) != tc.code {
				t.Fatalf("got %v, want %s", e, tc.code)
			}
			var count int
			if e := s.DB.QueryRow(t.Context(), "SELECT count(*) FROM commerce.orders").Scan(&count); e != nil || count != 0 {
				t.Fatal(count, e)
			}
		})
	}
}

func TestPickupBudgets(t *testing.T) {
	var l pickupLimits
	now := time.Now()
	v := Visit{Token: "cart"}
	for i := range 10 {
		v.Token = strconv.Itoa(i)
		if err := l.take(now, v, "search"); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.take(now, v, "search"); refused(err) != "pickup_search_limited" {
		t.Fatal(err)
	}
	if err := l.take(now, v, "select"); err != nil {
		t.Fatal(err)
	}
	if err := l.take(now.Add(time.Minute), v, "search"); err != nil {
		t.Fatal(err)
	}
}
