// Package forms coordinates same-origin submissions against the store's selected authority.
package forms

import (
	"context"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/challenge"
	"tabcommerce.io/storefront/internal/storeapi"
)

type Deps struct {
	WithdrawalKey      []byte
	Customer           func(context.Context, uuid.UUID, string) (*storeapi.Customer, error)
	ConfirmationSender func(context.Context, uuid.UUID, string, string, string, string) error
	ReadHost           func(context.Context, string) (uuid.UUID, error)
	DB                 *pgxpool.Pool
	Proofs             *challenge.Service
	Markets            func(context.Context, uuid.UUID) (*data.MarketDirectory, error)
	Host               func(context.Context, string) (uuid.UUID, error)
}
type Service struct {
	deps    Deps
	mu      sync.Mutex
	buckets map[bucketKey]bucket
	sweep   time.Time
}

func New(d Deps) *Service { return &Service{deps: d, buckets: make(map[bucketKey]bucket)} }

func (s *Service) store(ctx context.Context, host string) (uuid.UUID, error) {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return s.deps.Host(ctx, strings.ToLower(host))
}

// Comment and Comments: the store keeps no article comments of its own, so both answer unavailable.
func (s *Service) Comment(ctx context.Context, host string, _ storeapi.Shopper, _ storeapi.CommentInput) (storeapi.FormReceipt, error) {
	if _, err := s.store(ctx, host); err != nil {
		return storeapi.FormReceipt{}, err
	}
	return storeapi.FormReceipt{}, storeapi.Unavailable()
}

func (s *Service) Comments(ctx context.Context, host string, _ storeapi.CommentQuery) (storeapi.CommentList, error) {
	if _, err := s.store(ctx, host); err != nil {
		return storeapi.CommentList{}, err
	}
	return storeapi.CommentList{}, storeapi.Unavailable()
}
