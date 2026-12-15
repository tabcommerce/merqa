// Package themedata projects a store's own public data for authenticated theme development: what a shopper
// could see of its catalog, content, navigation and reviews, read from PostgreSQL in the shape the theme
// engine consumes. Data lives only in the current request; nothing is cached.
package themedata

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/catalogstock"
	"tabcommerce.io/domain/reviews"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/domain/storefront/discovery"
)

var (
	ErrInvalid     = errors.New("invalid public theme data request")
	ErrBusy        = errors.New("theme data request capacity reached; retry later")
	ErrUnavailable = errors.New("public theme data is temporarily unavailable")
)

type Deps struct {
	// DB holds the store's own catalog, content, navigation and reviews.
	DB *pgxpool.Pool
	// Markets is the store's stored market directory (runtime.Service.Directory).
	Markets func(context.Context, uuid.UUID) (*data.MarketDirectory, error)
}
type Service struct {
	deps    Deps
	mu      sync.Mutex
	active  map[uuid.UUID]int
	devices map[uuid.UUID]int
	total   int
}

func New(d Deps) *Service {
	return &Service{deps: d, active: map[uuid.UUID]int{}, devices: map[uuid.UUID]int{}}
}

type deviceContextKey struct{}

// WithDevice accepts only the identity established by developer bearer authorization.
func WithDevice(ctx context.Context, device uuid.UUID) context.Context {
	return context.WithValue(ctx, deviceContextKey{}, device)
}
func (s *Service) begin(ctx context.Context, store uuid.UUID) (context.Context, func(), error) {
	if store == uuid.Nil {
		return nil, nil, ErrInvalid
	}
	device, _ := ctx.Value(deviceContextKey{}).(uuid.UUID)
	s.mu.Lock()
	if s.total >= 32 || s.active[store] >= 2 || (device != uuid.Nil && s.devices[device] >= 1) {
		s.mu.Unlock()
		return nil, nil, ErrBusy
	}
	s.total++
	s.active[store]++
	if device != uuid.Nil {
		s.devices[device]++
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	return ctx, func() {
		cancel()
		s.mu.Lock()
		s.total--
		if device != uuid.Nil {
			s.devices[device]--
			if s.devices[device] == 0 {
				delete(s.devices, device)
			}
		}
		s.active[store]--
		if s.active[store] == 0 {
			delete(s.active, store)
		}
		s.mu.Unlock()
	}, nil
}

// read runs f on one read-only snapshot of the store in the market language mc names. A market or language
// the store's directory does not list is ErrInvalid; every other failure is ErrUnavailable.
func (s *Service) read(ctx context.Context, store uuid.UUID, mc data.Context, f func(*view) error) error {
	dir, err := s.deps.Markets(ctx, store)
	if err != nil {
		return ErrUnavailable
	}
	if dir == nil {
		dir = &data.MarketDirectory{}
	}
	sel, ok := storefront.Find(dir, mc.Market, mc.Locale)
	if !ok {
		return ErrInvalid
	}
	err = pgx.BeginTxFunc(ctx, s.deps.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		shop, err := q.NativeShopFacts(ctx)
		if err != nil {
			return err
		}
		stock := catalogstock.New(tx)
		facts, err := stock.NativeShop(ctx)
		if err != nil {
			return err
		}
		market, _, err := catalogstock.LoadMarket(ctx, stock, facts, sel.Market.ID, nil)
		if err != nil {
			return err
		}
		v := &view{ctx: ctx, q: q, store: store, shop: shop, sel: sel}
		v.catalog = discovery.Catalog{Q: discovery.New(tx), Market: market, Shop: facts, Locale: v.locale()}
		return f(v)
	})
	if err != nil && !errors.Is(err, ErrInvalid) {
		return ErrUnavailable
	}
	return err
}

// Page answers one storefront page's data: the route's own resource and every resource the theme references.
func (s *Service) Page(ctx context.Context, store uuid.UUID, mc data.Context, in data.PageDataRequest) (*data.PageData, error) {
	if data.ValidateContext(mc) != nil || data.ValidatePageRequest(in) != nil {
		return nil, ErrInvalid
	}
	ctx, done, err := s.begin(ctx, store)
	if err != nil {
		return nil, err
	}
	defer done()
	out := &data.PageData{}
	if err := s.read(ctx, store, mc, func(v *view) error { return v.page(in, out) }); err != nil {
		return nil, err
	}
	return out, nil
}
func (s *Service) Directory(ctx context.Context, store uuid.UUID) (*data.MarketDirectory, error) {
	ctx, done, err := s.begin(ctx, store)
	if err != nil {
		return nil, err
	}
	defer done()
	out, err := s.deps.Markets(ctx, store)
	if err != nil {
		return nil, ErrUnavailable
	}
	return out, nil
}

// Products answers a public product query: the whole shop, a search or a collection.
func (s *Service) Products(ctx context.Context, store uuid.UUID, mc data.Context, in data.ProductQuery) (*data.ProductQueryResult, error) {
	if data.ValidateContext(mc) != nil || data.ValidateQuery(in) != nil {
		return nil, ErrInvalid
	}
	ctx, done, err := s.begin(ctx, store)
	if err != nil {
		return nil, err
	}
	defer done()
	var out *data.ProductQueryResult
	err = s.read(ctx, store, mc, func(v *view) error {
		where := listing{collection: in.Collection}
		out, err = v.query(where, in)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Reviews answers one page of a product's approved reviews. A product a shopper cannot see has none. Review
// media is served by the Storefront's own host, so this projection lists none and a media-only page is empty.
func (s *Service) Reviews(ctx context.Context, store uuid.UUID, in data.ReviewRequest) (reviews.List, error) {
	if in.ProductID < 1 || in.Page < 0 || in.Page > 1000 || in.Rating < 0 || in.Rating > 5 {
		return reviews.List{}, ErrInvalid
	}
	ctx, done, err := s.begin(ctx, store)
	if err != nil {
		return reviews.List{}, err
	}
	defer done()
	var out reviews.List
	err = s.read(ctx, store, data.Context{}, func(v *view) error {
		items, err := v.products([]int64{in.ProductID}, nil)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			out = emptyReviews(max(in.Page, 1), false)
			return nil
		}
		out, err = v.reviews(in.ProductID, items[0].Title, in)
		return err
	})
	if err != nil {
		return reviews.List{}, err
	}
	return out, nil
}
