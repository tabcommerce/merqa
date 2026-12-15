package reviews_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/modules/reviews"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

// A signed-in customer reviews what they bought once the order is completed:
// one review per product of a purchase, back in moderation whenever rewritten.
func TestBuyerReviewsAProductOfACompletedOrder(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Markets(nativefixture.USMarket)
	s.FlatShipping("us", "Standard", "5")
	s.Gateways("cod")
	tee := s.Product("Tee", "tee", "10")
	mug := s.Product("Mug", "mug", "5")
	ada := s.Customer("ada@example.test")
	host := func(context.Context, string) (uuid.UUID, error) { return s.ID, nil }
	who := func(session string) int64 {
		if session == "ada" {
			return ada
		}
		return 0
	}
	carts := cart.New(cart.Deps{DB: db, Host: host,
		Markets: func(context.Context, uuid.UUID) (*data.MarketDirectory, error) {
			return markets.BuildDirectory([]byte(nativefixture.USMarket))
		},
		Customer: func(_ context.Context, _ uuid.UUID, session string) (cart.Customer, error) {
			return cart.Customer{ID: who(session), Email: "ada@example.test"}, nil
		}})
	visit := cart.Visit{Host: "shop.test", Market: "us", Locale: "en_US", Customer: "ada"}
	_, token, err := carts.Cart(ctx, visit, cart.Change{Add: tee, Quantity: 2})
	if err != nil {
		t.Fatal(err)
	}
	visit.Token = token
	home := map[string]any{"email": "ada@example.test", "first_name": "Ada", "last_name": "Lovelace", "address_1": "1 Main St", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}
	checkout, _, err := carts.UpdateCustomer(ctx, visit, storeapi.CustomerInput{BillingAddress: home, ShippingAddress: home})
	if err != nil {
		t.Fatal(err)
	}
	placed, _, err := carts.Submit(ctx, visit, storeapi.SubmitInput{BillingAddress: home, ShippingAddress: home, PaymentMethod: "cod", ExpectedTotal: checkout.Cart.Total})
	if err != nil {
		t.Fatal(err)
	}

	svc := reviews.New(reviews.Deps{DB: db, Host: host, Now: time.Now, Limits: reviews.SubmitLimits{PerLink: 1000, PerAddress: 1000},
		Customer: func(_ context.Context, _ uuid.UUID, session string) (int64, error) { return who(session), nil }})
	review := reviews.Input{ProductID: tee, Rating: 5, Text: " Fits well. "}

	// An order that is not completed yet has nothing to review.
	if got, err := svc.Context(ctx, "shop.test", "ada", reviews.Input{}); err != nil || len(got.Orders) != 0 {
		t.Fatalf("open order offered for review: %+v %v", got, err)
	}
	if _, err := svc.Submit(ctx, "shop.test", "ada", review); !errors.Is(err, reviews.ErrPurchase) {
		t.Fatalf("review of an open order: %v", err)
	}
	s.Exec(`UPDATE commerce.orders SET order_state = 'completed'`)

	got, err := svc.Context(ctx, "shop.test", "ada", reviews.Input{})
	if err != nil || len(got.Orders) != 1 || got.Orders[0].Number != placed.Order.Number || len(got.Orders[0].Items) != 1 ||
		got.Orders[0].Items[0].ProductID != tee || got.Orders[0].Items[0].Quantity != 2 || got.Orders[0].Items[0].Review != nil {
		t.Fatalf("context: %+v %v", got, err)
	}
	for name, session := range map[string]string{"a guest": "", "another session": "bob"} {
		if _, err := svc.Submit(ctx, "shop.test", session, review); !errors.Is(err, reviews.ErrIdentity) {
			t.Errorf("%s reviewed the purchase: %v", name, err)
		}
	}
	if _, err := svc.Submit(ctx, "shop.test", "ada", reviews.Input{ProductID: mug, Rating: 5, Text: "Nice"}); !errors.Is(err, reviews.ErrPurchase) {
		t.Fatalf("review of a product that was not bought: %v", err)
	}
	var refusal *storeapi.Error
	if _, err := svc.Submit(ctx, "shop.test", "ada", reviews.Input{ProductID: tee, Rating: 0, Text: "x"}); !errors.As(err, &refusal) || refusal.Code != "invalid_review" {
		t.Fatalf("a review without a rating: %v", err)
	}
	if _, err := svc.Submit(ctx, "shop.test", "ada", reviews.Input{ProductID: tee, Rating: 5, Text: "x", MediaIDs: []int64{1}}); !errors.As(err, &refusal) || refusal.Status != 503 {
		t.Fatalf("a review with media: %v", err)
	}

	first, err := svc.Submit(ctx, "shop.test", "ada", review)
	if err != nil || first.ID == 0 || first.Text != "Fits well." || first.Reviewer != "Ada Lovelace" || !first.Verified || first.Status != "unapproved" || first.ProductName != "Tee" {
		t.Fatalf("submit: %+v %v", first, err)
	}
	got, err = svc.Context(ctx, "shop.test", "ada", reviews.Input{ProductID: tee})
	if err != nil || len(got.Orders) != 1 || got.Orders[0].Items[0].Review == nil || got.Orders[0].Items[0].Review.ID != first.ID || got.Orders[0].Items[0].Review.Version != first.Version {
		t.Fatalf("the saved review did not come back: %+v %v", got, err)
	}
	// Writing it again replaces it; a stale version is refused.
	if _, err := svc.Submit(ctx, "shop.test", "ada", reviews.Input{ProductID: tee, Rating: 4, Text: "Shrank.", Version: "999"}); !errors.As(err, &refusal) || refusal.Code != "review_changed" {
		t.Fatalf("stale rewrite: %v", err)
	}
	second, err := svc.Submit(ctx, "shop.test", "ada", reviews.Input{ProductID: tee, Rating: 4, Text: "Shrank.", Version: first.Version})
	if err != nil || second.ID != first.ID || second.Version == first.Version || second.Status != "unapproved" {
		t.Fatalf("rewrite: %+v %v", second, err)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.review_records WHERE product_id = $1 AND rating = 4 AND body = 'Shrank.' AND verified AND status = 'unapproved'`, tee); n != 1 {
		t.Fatalf("review rows: %d, want 1", n)
	}
	// A theme preview reads but never writes.
	preview := reviews.New(reviews.Deps{DB: db, ReadHost: func(context.Context, string) (uuid.UUID, bool, error) { return s.ID, true, nil }})
	if _, err := preview.Submit(ctx, "tok.preview.test", "ada", review); !errors.Is(err, reviews.ErrPreviewReadOnly) {
		t.Fatalf("a preview wrote a review: %v", err)
	}
}
