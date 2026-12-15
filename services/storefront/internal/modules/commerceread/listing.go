package commerceread

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/jackc/pgx/v5/pgconn"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/domain/storefront/discovery"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/storeapi"
)

const (
	maxPageSize = 48
)

// listing is where a product query looks: the whole shop or a collection.
type listing struct {
	collection int64
	cursorKey  *sealedbox.PrivateKey
}

// Query answers a public product query in the selected market language.
func (r Reader) Query(ctx context.Context, store uuid.UUID, mc data.Context, query data.ProductQuery) (*data.ProductQueryResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var out *data.ProductQueryResult
	err := r.read(ctx, store, mc, func(s *snapshot) error {
		if query.Collection > 0 {
			visible, err := s.collections([]int64{query.Collection}, nil)
			if err != nil {
				return err
			}
			if len(visible) == 0 {
				return &storeapi.Error{Code: "merqa_collection_not_found", Status: 404, Message: "Collection not found."}
			}
		}
		res, err := s.query(listing{collection: query.Collection, cursorKey: r.CursorKey}, query)
		out = res
		return err
	})
	var pg *pgconn.PgError
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &pg) && pg.Code == "57014" {
		return nil, &storeapi.Error{Code: "merqa_query_budget_exceeded", Status: 503, Message: "Query budget exceeded."}
	}
	return out, err
}

func (s *snapshot) query(where listing, in data.ProductQuery) (*data.ProductQueryResult, error) {
	in.Collection = where.collection
	catalog := discovery.Catalog{Q: s.discovery, Market: s.market.Market, Shop: s.shop, Locale: s.locale()}
	var out *data.ProductQueryResult
	var ids []int64
	var err error
	if in.First != 0 || in.Last != 0 || in.After != "" || in.Before != "" {
		out, ids, err = s.cursorPage(catalog, where.cursorKey, in.Normalized())
	} else {
		out, ids, err = catalog.List(s.ctx, in)
	}
	if err == discovery.ErrFilter || err == discovery.ErrCapacity {
		return nil, &storeapi.Error{Code: err.Error(), Status: 400, Message: "Invalid product filters."}
	}
	if err != nil {
		return nil, err
	}
	items, err := s.products(ids, nil)
	if err != nil {
		return nil, err
	}
	out.Products = ordered(items, ids)
	return out, nil
}
