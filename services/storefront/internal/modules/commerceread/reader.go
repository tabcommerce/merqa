// Package commerceread reads the storefront's catalog, content and navigation
// from the store's own commerce.* tables. One request reads one repeatable-read
// snapshot; nothing here calls another service.
package commerceread

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/commerce/catalogstock"
	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/domain/storefront/discovery"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

// ErrUnavailable: the store, or the market the request names, cannot be read.
var ErrUnavailable = catalogstock.ErrUnavailable

// BuyerCatalog resolves the cart selection and current membership in the
// same snapshot as the prices. Only attach it to a request-local Reader.
type BuyerCatalog func(context.Context, *sqlc.Queries, uuid.UUID) ([]string, error)

type Reader struct {
	BuyerCatalog BuyerCatalog
	DB           interface {
		sqlc.DBTX
		BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
	}
	// UGCHost is the dedicated host review media is served from.
	UGCHost   string
	CursorKey *sealedbox.PrivateKey
}

// snapshot is one request's view: the shop, the selected market language and
// its money, all read inside the same transaction.
type snapshot struct {
	discovery      *discovery.Queries
	ctx            context.Context
	q              *sqlc.Queries
	store          uuid.UUID
	rows           []catalogstock.MarketRow
	taxRules       []pricing.TaxRule
	shop           catalogstock.NativeShopRow
	dir            *data.MarketDirectory
	sel            markets.Selection
	market         Market
	sourceLanguage bool
	now            time.Time
}

func (r Reader) read(ctx context.Context, store uuid.UUID, mc data.Context, f func(*snapshot) error) error {
	if r.DB == nil || store == uuid.Nil {
		return ErrUnavailable
	}
	return pgx.BeginTxFunc(ctx, r.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		s := &snapshot{discovery: discovery.New(tx), ctx: ctx, q: sqlc.New(tx), store: store}
		shop, err := s.q.CatalogStock().NativeShop(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnavailable
		}
		if err != nil {
			return err
		}
		s.shop = shop
		var assigned []string
		if r.BuyerCatalog != nil {
			assigned, err = r.BuyerCatalog(ctx, s.q, store)
			if err != nil {
				return err
			}
		}
		market, rows, err := catalogstock.LoadBuyerCatalogs(ctx, s.q.CatalogStock(), shop, mc.Market, nil, assigned)
		if len(assigned) > 0 && errors.Is(err, catalogstock.ErrUnavailable) {
			// The catalog may have been withdrawn or use another market's money.
			market, rows, err = catalogstock.LoadMarket(ctx, s.q.CatalogStock(), shop, mc.Market, nil)
		}
		if err != nil {
			return err
		}
		s.rows = rows
		s.market = Market{market}
		raw, _ := marshal(rows)
		if s.dir, err = markets.BuildDirectory(raw); err != nil {
			return ErrUnavailable
		}
		sel, ok := markets.Find(s.dir, mc.Market, mc.Locale)
		if !ok {
			return ErrUnavailable
		}
		s.sel = sel
		primary, _ := markets.Find(s.dir, "", "")
		s.sourceLanguage = sel.Locale == primary.Locale
		return f(s)
	})
}

// locale is the language this request browses in: the selected market language, not the market's first one.
func (s *snapshot) locale() string {
	if s.sel.Locale == "" {
		return "en_US"
	}
	return s.sel.Locale
}

// Source overrides belong to the primary language. A different language
// uses its own overrides or the localized title and body.
func (s *snapshot) searchListing(text map[string]string, title, seoTitle, description string) (string, string) {
	if !s.sourceLanguage && s.sel.Locale != "" {
		seoTitle, description = "", ""
	}
	seoTitle = pick(strings.TrimSpace(text["seo_title"]), strings.TrimSpace(seoTitle))
	description = pick(strings.TrimSpace(text["seo_description"]), strings.TrimSpace(description))
	return pick(seoTitle, title), description
}

// shopData is the shop as themes see it in the selected market language.
func (s *snapshot) shopData() data.Shop {
	symbol := storefront.CurrencySymbol(s.market.Money.Currency)
	shop := data.Shop{
		Market: s.sel.Market.ID, URLPrefix: s.sel.Prefix, Name: s.shop.Name, Locale: s.locale(),
		Currency: s.market.Money.Currency, CurrencyDecimals: s.market.Money.Decimals, CurrencySymbol: symbol,
	}
	storefront.LocalizeMoney(&shop)
	return shop
}
