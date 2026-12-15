package catalog

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

func TestQueryReadsTheStoresCatalogInTheChosenMarket(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Markets(nativefixture.USMarket)
	s.Product("Tee", "tee", "10")
	s.Product("Mug", "mug", "4")
	host := func(_ context.Context, name string) (uuid.UUID, error) {
		if name != "shop.test" {
			return uuid.Nil, sites.ErrUnknownHost
		}
		return s.ID, nil
	}
	svc := New(Deps{CatalogReader: commerceread.Reader{DB: db}, Host: host, PublicHost: host,
		Markets: func(context.Context, uuid.UUID) (*data.MarketDirectory, error) {
			return markets.BuildDirectory([]byte(nativefixture.USMarket))
		}})

	got, err := svc.Query(ctx, "Shop.test:443", "", "", data.ProductQuery{Search: "tee"})
	if err != nil || len(got.Products) != 1 || got.Products[0].Title != "Tee" || got.Products[0].URL != "/products/tee" {
		t.Fatalf("primary market: %+v %v", got, err)
	}
	got, err = svc.Query(ctx, "shop.test", "fr", "fr_FR", data.ProductQuery{})
	if err != nil || len(got.Products) != 2 || got.Products[0].URL[:4] != "/fr/" {
		t.Fatalf("french market: %+v %v", got, err)
	}
	if _, err := svc.Query(ctx, "shop.test", "nowhere", "", data.ProductQuery{}); !errors.Is(err, ErrUnknownMarket) {
		t.Fatalf("unknown market: %v", err)
	}
	if _, err := svc.Query(ctx, "other.test", "", "", data.ProductQuery{}); !errors.Is(err, sites.ErrUnknownHost) {
		t.Fatalf("unknown host: %v", err)
	}
	if out, err := svc.Observe(ctx, "shop.test", "", "", nil, true, storeapi.DiscoveryEvent{}); err != nil || out != (storeapi.DiscoveryResult{}) {
		t.Fatalf("discovery: %+v %v", out, err)
	}
	if _, err := svc.Observe(ctx, "other.test", "", "", nil, true, storeapi.DiscoveryEvent{}); !errors.Is(err, sites.ErrUnknownHost) {
		t.Fatalf("discovery on an unknown host: %v", err)
	}
}
