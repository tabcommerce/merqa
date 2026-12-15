// Package cart is the store's own cart and checkout: the cart is kept in
// PostgreSQL, Go prices it (catalogs, promotions, tax, delivery), and an order
// is written with its stock decrement in one transaction. The only call out of
// the process is to the Payments process, for an order a provider is paid for,
// after that transaction is committed (checkout_payment.go).
package cart

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	ledger "tabcommerce.io/domain/payments"
	"tabcommerce.io/domain/storefront/data"
	labels "tabcommerce.io/platform/shippinglabels"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/storeapi"
)

var (
	ErrMarket = errors.New("unknown market or language")
	// ErrSignedOut: the customer's session ended (signed out elsewhere, removed).
	ErrSignedOut = errors.New("customer session ended")
)

// Customer is the signed-in shopper a visit's customer cookie names.
type Customer struct {
	ID    int64
	Email string
}

type Deps struct {
	Pickup labels.PickupLookup
	DB     *pgxpool.Pool
	// Host resolves a request host to its store.
	Host    func(context.Context, string) (uuid.UUID, error)
	Markets func(context.Context, uuid.UUID) (*data.MarketDirectory, error)
	// Customer resolves the customer cookie; a guest or an ended session is the zero Customer.
	Customer func(ctx context.Context, store uuid.UUID, session string) (Customer, error)
	// Wishlist changes and answers the signed-in customer's wishlist.
	Wishlist func(ctx context.Context, store uuid.UUID, session string, add []int64, remove int64) (*storeapi.Wishlist, error)
	Now      func() time.Time
	// Logger receives the event bus's own errors; nil uses the process default.
	Logger *slog.Logger
	// Payments is the Payments process, which charges a provider for an order this checkout placed.
	// Without it the checkout offers only the methods the store settles itself.
	Payments *ledger.CheckoutClient
}

type Service struct {
	deps   Deps
	limits pickupLimits
}

func New(d Deps) *Service {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	return &Service{deps: d}
}

// Visit is one browser request: the store host, the market choice, the cart
// cookie's token and the customer cookie's session.
type Visit struct {
	Pickup                                bool
	Host, Market, Locale, Token, Customer string
	Shopper                               storeapi.Shopper
	// Country is the shopper's country as the edge saw it ("" when unknown).
	Country string
	// Tracking carries the request's consent, _fbp and _fbc cookies and its Sec-GPC header, for the
	// conversion context of an order (conversion.go); nil records none.
	Tracking *http.Request
	// Secure says the store is served over TLS: the consent cookie's name and the checkout address's scheme.
	Secure bool
}

func (s *Service) now() time.Time {
	if s.deps.Now != nil {
		return s.deps.Now()
	}
	return time.Now()
}

// visit is a Visit resolved to its store and market language.
type visit struct {
	Visit
	store    uuid.UUID
	sel      markets.Selection
	customer Customer
}

func (s *Service) resolve(ctx context.Context, v Visit) (visit, error) {
	host := v.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(host)
	store, err := s.deps.Host(ctx, host)
	if err != nil {
		return visit{}, err
	}
	dir := &data.MarketDirectory{}
	if s.deps.Markets != nil {
		if dir, err = s.deps.Markets(ctx, store); err != nil {
			return visit{}, err
		}
	}
	sel, ok := markets.Find(dir, v.Market, v.Locale)
	if !ok {
		return visit{}, ErrMarket
	}
	if v.Pickup {
		v.Pickup = false
		if s.deps.Pickup != nil {
			v.Pickup, err = s.deps.Pickup.PickupConnected(ctx)
			if err != nil {
				return visit{}, err
			}
		}
	}
	out := visit{Visit: v, store: store, sel: sel}
	_, preview := sites.CurrentPreview(ctx)
	if v.Customer != "" && s.deps.Customer != nil && !preview {
		if out.customer, err = s.deps.Customer(ctx, store, v.Customer); err != nil {
			return visit{}, err
		}
	}
	return out, nil
}

// Wishlist is the signed-in customer's wishlist; a guest's stays in the browser.
func (s *Service) Wishlist(ctx context.Context, v Visit) (*storeapi.Wishlist, error) {
	return s.SaveWishlist(ctx, v, nil, nil)
}

// SaveWishlist puts add (newest first) in front of the customer's wishlist and takes remove out.
func (s *Service) SaveWishlist(ctx context.Context, v Visit, add, remove []int64) (*storeapi.Wishlist, error) {
	if s.deps.Wishlist == nil || v.Customer == "" {
		return nil, ErrSignedOut
	}
	host := v.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(host)
	store, err := s.deps.Host(ctx, host)
	if err != nil {
		return nil, err
	}
	if _, preview := sites.CurrentPreview(ctx); preview {
		return nil, ErrSignedOut
	}
	var id int64
	if len(remove) > 0 {
		id = remove[0]
	}
	return s.deps.Wishlist(ctx, store, v.Customer, add, id)
}
