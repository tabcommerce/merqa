package reviews_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/reviewtoken"
	reviewroutes "tabcommerce.io/storefront/internal/http/routes/reviews"
	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/modules/reviews"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

// completedOrder places a guest order for two units of a product and completes it.
func completedOrder(t *testing.T, db *pgxpool.Pool, s nativefixture.Store, product int64) (id int64, number, key string) {
	t.Helper()
	ctx := t.Context()
	carts := cart.New(cart.Deps{DB: db, Host: func(context.Context, string) (uuid.UUID, error) { return s.ID, nil },
		Markets: func(context.Context, uuid.UUID) (*data.MarketDirectory, error) {
			return markets.BuildDirectory([]byte(nativefixture.USMarket))
		},
		Customer: func(context.Context, uuid.UUID, string) (cart.Customer, error) { return cart.Customer{}, nil }})
	visit := cart.Visit{Host: "shop.test", Market: "us", Locale: "en_US"}
	_, token, err := carts.Cart(ctx, visit, cart.Change{Add: product, Quantity: 2})
	if err != nil {
		t.Fatal(err)
	}
	visit.Token = token
	home := map[string]any{"email": "ada@example.test", "first_name": "Ada", "last_name": "Lovelace", "address_1": "1 Main St", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}
	checkout, _, err := carts.UpdateCustomer(ctx, visit, storeapi.CustomerInput{BillingAddress: home, ShippingAddress: home})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := carts.Submit(ctx, visit, storeapi.SubmitInput{BillingAddress: home, ShippingAddress: home, PaymentMethod: "cod", ExpectedTotal: checkout.Cart.Total}); err != nil {
		t.Fatal(err)
	}
	s.Exec(`UPDATE commerce.orders SET order_state = 'completed'`)
	if err := db.QueryRow(ctx, `SELECT id, COALESCE(number, id::text), order_key FROM commerce.orders`).Scan(&id, &number, &key); err != nil || key == "" {
		t.Fatalf("placed order: %d %q %q %v", id, number, key, err)
	}
	return id, number, key
}

// invitationBinding is the purchase binding Jobs seals into an invitation link
// (services/jobs queries/reviews.sql: order id, billing email and order key).
func invitationBinding(order int64, email, orderKey string) string {
	sum := sha256.Sum256([]byte(strconv.FormatInt(order, 10) + "\n" + email + "\n" + orderKey))
	return hex.EncodeToString(sum[:])
}

// A guest's submission stands on a review link token alone: sealed with this store's key, for this
// store, unexpired, for the purchase use, and bound to the order it names. One link and one client
// address submit only so often per store (TestReviewSubmissionsAreLimitedPerLinkAndAddress). Uploads
// in flight are capped per process (429 before the body is read); that cap does not hold back a
// submission.
func TestSubmissionIsTokenBoundAndRateLimited(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Markets(nativefixture.USMarket)
	s.FlatShipping("us", "Standard", "5")
	s.Gateways("cod")
	tee := s.Product("Tee", "tee", "10")
	order, number, orderKey := completedOrder(t, db, s, tee)

	key := make([]byte, 32)
	rand.Read(key)
	wrongKey := make([]byte, 32)
	rand.Read(wrongKey)
	now := time.Now()
	var hold atomic.Bool
	entered, release := make(chan struct{}, 64), make(chan struct{})
	host := func(context.Context, string) (uuid.UUID, error) {
		if hold.Load() {
			entered <- struct{}{}
			<-release
		}
		return s.ID, nil
	}
	svc := reviews.New(reviews.Deps{DB: db, Host: host, Now: func() time.Time { return now },
		Key: func(_ context.Context, id uuid.UUID) ([]byte, error) {
			if id != s.ID {
				return nil, errors.New("no key")
			}
			return key, nil
		}})
	issue := func(k []byte, c reviewtoken.Claims) string {
		t.Helper()
		token, err := reviewtoken.Issue(k, c)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	binding := invitationBinding(order, "ada@example.test", orderKey)
	claims := reviewtoken.Claims{Store: s.ID.String(), Order: order, Binding: binding, Expires: now.Add(time.Hour).Unix()}
	valid := issue(key, claims)
	with := func(change func(*reviewtoken.Claims)) reviewtoken.Claims { c := claims; change(&c); return c }
	unsubscribe, err := reviewtoken.IssueUnsubscribe(key, s.ID.String(), order, binding)
	if err != nil {
		t.Fatal(err)
	}
	tampered := []byte(valid)
	tampered[len(tampered)/2] ^= 1
	refused := map[string]string{
		"no token":                      "",
		"a tampered token":              string(tampered),
		"a truncated token":             valid[:len(valid)-4],
		"a token sealed by another key": issue(wrongKey, claims),
		"a token for another store":     issue(key, with(func(c *reviewtoken.Claims) { c.Store = uuid.NewString() })),
		"an expired token":              issue(key, with(func(c *reviewtoken.Claims) { c.Expires = now.Unix() })),
		"an unsubscribe-only token":     unsubscribe,
		"a token bound to another order key": issue(key, with(func(c *reviewtoken.Claims) {
			c.Binding = invitationBinding(order, "ada@example.test", "wc_order_other")
		})),
		"a token bound to another buyer": issue(key, with(func(c *reviewtoken.Claims) {
			c.Binding = invitationBinding(order, "eve@example.test", orderKey)
		})),
	}
	review := reviews.Input{ProductID: tee, Rating: 5, Text: "Fits well."}
	for name, token := range refused {
		in := review
		in.Token = token
		if _, err := svc.Submit(ctx, "shop.test", "", in); !errors.Is(err, reviews.ErrIdentity) {
			t.Errorf("%s submitted a review: %v", name, err)
		}
		if _, err := svc.Context(ctx, "shop.test", "", reviews.Input{Token: token}); !errors.Is(err, reviews.ErrIdentity) {
			t.Errorf("%s read the purchase: %v", name, err)
		}
	}
	// A well-sealed token for an order this store does not have opens nothing.
	stray := issue(key, with(func(c *reviewtoken.Claims) { c.Order = order + 1000 }))
	if _, err := svc.Submit(ctx, "shop.test", "", reviews.Input{ProductID: tee, Rating: 5, Text: "x", Token: stray}); !errors.Is(err, reviews.ErrPurchase) {
		t.Errorf("a token for an unknown order: %v", err)
	}
	// The key is looked up for the host's store: the same token on another store's host is refused.
	elsewhere := reviews.New(reviews.Deps{DB: db, Host: func(context.Context, string) (uuid.UUID, error) { return uuid.New(), nil }, Now: func() time.Time { return now },
		Key: func(context.Context, uuid.UUID) ([]byte, error) { return key, nil }})
	if _, err := elsewhere.Submit(ctx, "other.test", "", reviews.Input{ProductID: tee, Rating: 5, Text: "x", Token: valid}); !errors.Is(err, reviews.ErrIdentity) {
		t.Errorf("another store accepted this store's token: %v", err)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.review_records`); n != 0 {
		t.Fatalf("refused submissions stored %d reviews", n)
	}

	t.Run("invitation link", func(t *testing.T) {
		in := review
		in.Token = valid
		saved, err := svc.Submit(ctx, "shop.test", "", in)
		if err != nil || saved.ID == 0 || saved.Status != "unapproved" || !saved.Verified || saved.Reviewer != "Ada Lovelace" {
			t.Fatalf("submit by link: %+v %v", saved, err)
		}
		// The link names one order: another order number with it is refused, its own is accepted.
		in.OrderNumber = number + "9"
		if _, err := svc.Submit(ctx, "shop.test", "", in); !errors.Is(err, reviews.ErrIdentity) {
			t.Fatalf("a link used for another order number: %v", err)
		}
		in.OrderNumber, in.Version = number, saved.Version
		again, err := svc.Submit(ctx, "shop.test", "", in)
		if err != nil || again.ID != saved.ID || again.Version == saved.Version {
			t.Fatalf("rewrite by link: %+v %v", again, err)
		}
		if n := s.Count(`SELECT count(*) FROM commerce.review_records WHERE product_id = $1`, tee); n != 1 {
			t.Fatalf("reviews of the purchase: %d, want 1", n)
		}
	})

	// The routes as the service registers them: 8 uploads in flight, the ninth is 429 with Retry-After.
	router := chi.NewRouter()
	reviewroutes.RegisterWithShell(router, svc, slog.New(slog.NewTextHandler(io.Discard, nil)), false, "", nil)
	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "http://shop.test/api/storefront/v1/reviews"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://shop.test")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	const upload = `{"order_number":"1001","product_id":2,"name":"a.jpg","mime_type":"image/jpeg","bytes":"AA==","idempotency_key":"abcdefghijklmnop"}`
	const slots = 8
	hold.Store(true)
	done := make(chan int, slots)
	for range slots {
		go func() { done <- post("/upload", upload).Code }()
	}
	for range slots {
		<-entered
	}
	hold.Store(false)
	if w := post("/upload", upload); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("upload over capacity: %d %v", w.Code, w.Header())
	}
	// Submission takes no upload slot: with every slot held a bad token is still answered 401.
	if w := post("/submit", `{"product_id":`+strconv.FormatInt(tee, 10)+`,"rating":5,"text":"Fits well.","token":"`+string(tampered)+`"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("submission while uploads are at capacity: %d %s", w.Code, w.Body)
	}
	close(release)
	for range slots {
		if code := <-done; code != http.StatusServiceUnavailable {
			t.Fatalf("held upload: %d", code)
		}
	}
	if w := post("/upload", upload); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("upload slots not returned: %d", w.Code)
	}
	cross := httptest.NewRequest("POST", "http://shop.test/api/storefront/v1/reviews/submit", strings.NewReader(`{"product_id":1,"rating":5,"text":"x"}`))
	cross.Header.Set("Content-Type", "application/json")
	cross.Header.Set("Origin", "http://evil.test")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, cross)
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin submission: %d", w.Code)
	}
}
