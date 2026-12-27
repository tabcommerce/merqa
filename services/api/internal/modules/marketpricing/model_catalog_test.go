package marketpricing

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

func TestRejectFutureSaleItemPrice(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	store := pgtest.Store(t, db)
	service := New(Deps{DB: db})
	version := uuid.New()
	if _, err := db.Exec(ctx, `WITH seed AS (INSERT INTO commerce.catalog_settings(version) VALUES($1) RETURNING version) SELECT commerce.replace_catalogs('[{"id":"retail","currency":"EUR","currency_decimals":2}]') FROM seed`, version); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES
		(10,'Coat','coat','active','simple'), (20,'Hat','hat','active','variable'),
		(30,'Shirt','shirt','draft','simple');
		INSERT INTO commerce.product_variants(id,product_id,status) VALUES (21,20,'publish'),(22,20,'private')`); err != nil {
		t.Fatal(err)
	}
	item := func(id int64) uuid.UUID {
		var key uuid.UUID
		if err := db.QueryRow(ctx, `SELECT coalesce((SELECT id FROM commerce.sale_items WHERE coalesce(variant_id,product_id)=$1),gen_random_uuid())`, id).Scan(&key); err != nil {
			t.Fatal(err)
		}
		return key
	}
	price := "12.50"
	for _, id := range []int64{99, 20, 22, 30} {
		_, err := service.savePGCatalogPrices(ctx, audit.Actor{StoreID: store}, "retail", version.String(), uuid.New(), []CatalogPrice{
			{SaleItemID: item(10), PriceVersion: "absent", Price: &price}, {SaleItemID: item(id), PriceVersion: "absent", Price: &price},
		})
		var invalid *PriceListError
		if !errors.As(err, &invalid) {
			t.Errorf("mixed batch with target %d: expected validation error, got %v", id, err)
		}
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind)
		VALUES (99,'New','new','active','simple')`); err != nil {
		t.Fatal(err)
	}
	got, err := service.CatalogPrices(ctx, store, "retail", []int64{10, 99})
	if err != nil || len(got.Prices) != 2 || got.Prices[0].Price != nil || got.Prices[1].Price != nil {
		t.Fatalf("rejected batch leaked a price to an existing or future product: %+v, %v", got, err)
	}
	got, err = service.savePGCatalogPrices(ctx, audit.Actor{StoreID: store}, "retail", version.String(), uuid.New(), []CatalogPrice{
		{SaleItemID: item(10), PriceVersion: "absent", Price: &price}, {SaleItemID: item(21), PriceVersion: "absent", Price: &price},
	})
	if err != nil || len(got.Prices) != 2 || got.Prices[0].Price == nil || got.Prices[1].Price == nil {
		t.Fatalf("valid simple and variant prices: %+v, %v", got, err)
	}
}

func TestPreviewBindsCatalogAndSaleIdentity(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	store := pgtest.Store(t, db)
	service := New(Deps{DB: db})
	if _, err := db.Exec(ctx, `
		INSERT INTO commerce.catalog_settings DEFAULT VALUES; SELECT commerce.replace_catalogs('[{"id":"retail","currency":"EUR","currency_decimals":2},{"id":"other","currency":"EUR","currency_decimals":2}]');
		INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(10,'Tea','tea','active','simple')`); err != nil {
		t.Fatal(err)
	}
	price := "8.00"
	now, err := service.CatalogPrices(ctx, store, "retail", []int64{10})
	if err != nil {
		t.Fatal(err)
	}
	defs, err := service.Catalogs(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	in := PriceListInput{RequestKey: uuid.New(), ExpectedVersion: defs.Version, List: &PriceList{Fields: []string{PriceFieldPrice}, Rows: []PriceListRow{{SaleItemID: now.Prices[0].SaleItemID, ExpectedPriceVersion: now.Prices[0].PriceVersion, Price: &price}}}}
	preview, err := service.PreviewCatalogPriceList(ctx, store, "retail", in)
	if err != nil || !preview.Valid || preview.Token == "" {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	stale := func(catalog string) {
		t.Helper()
		if _, err := service.pgCatalogPriceList(ctx, audit.Actor{StoreID: store}, catalog, in, preview.Token); !errors.Is(err, ErrPriceListStale) {
			t.Errorf("reused preview for %s: %v", catalog, err)
		}
	}
	stale("other")
	if _, err := db.Exec(ctx, `DELETE FROM commerce.products WHERE id=10;
		INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(10,'Tea','tea','active','simple')`); err != nil {
		t.Fatal(err)
	}
	stale("retail")
}

func TestValidateMergedQuantityPrices(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	store := pgtest.Store(t, db)
	service := New(Deps{DB: db})
	if _, err := db.Exec(ctx, `
		INSERT INTO commerce.catalog_settings DEFAULT VALUES; SELECT commerce.replace_catalogs('[{"id":"retail","currency":"EUR","currency_decimals":2}]');
		INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(10,'Tea','tea','active','simple')`); err != nil {
		t.Fatal(err)
	}
	settings, err := service.Catalogs(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	write := func(price string, tiers *[]CatalogQuantityPrice) error {
		now, err := service.CatalogPrices(ctx, store, "retail", []int64{10})
		if err != nil {
			t.Fatal(err)
		}
		_, err = service.savePGCatalogPrices(ctx, audit.Actor{StoreID: store}, "retail", settings.Version, uuid.New(), []CatalogPrice{{SaleItemID: now.Prices[0].SaleItemID, PriceVersion: now.Prices[0].PriceVersion, Price: &price, QuantityPrices: tiers}})
		return err
	}
	tiers := []CatalogQuantityPrice{{MinimumQuantity: 2, Price: "7.00"}}
	if err := write("8.00", &tiers); err != nil {
		t.Fatal(err)
	}
	price := "6.00"
	var invalid *PriceListError
	if err := write(price, nil); !errors.As(err, &invalid) {
		t.Errorf("retained tier above new fixed price: %v", err)
	}
	now, err := service.CatalogPrices(ctx, store, "retail", []int64{10})
	if err != nil {
		t.Fatal(err)
	}
	defs, err := service.Catalogs(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	in := PriceListInput{RequestKey: uuid.New(), ExpectedVersion: defs.Version, List: &PriceList{Fields: []string{PriceFieldPrice}, Rows: []PriceListRow{{SaleItemID: now.Prices[0].SaleItemID, ExpectedPriceVersion: now.Prices[0].PriceVersion, Price: &price}}}}
	p, err := service.PreviewCatalogPriceList(ctx, store, "retail", in)
	if err != nil || p.Valid || p.Summary.Invalid != 1 {
		t.Errorf("expected rejected price decrease: %+v %v", p, err)
	}
	if err := write(price, &[]CatalogQuantityPrice{}); err != nil {
		t.Fatalf("clearing tiers in same patch: %v", err)
	}
}
