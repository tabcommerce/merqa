package discounts

import (
	"errors"
	"github.com/jackc/pgx/v5/pgxpool"
	"testing"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

// A discount's collections and gift are checked against the store's own catalog: a store that was never
// connected to anything validates what it holds, and what it does not hold, or what another store holds, is
// refused as before (400 discount_invalid).
func TestDiscountValidationUsesNativeCatalog(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	peerDB := pgtest.IsolatedPool(t)
	ctx := t.Context()
	for _, seed := range []struct {
		db  *pgxpool.Pool
		sql string
	}{
		{db, `INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(7,'Mug','mug','simple','active'),(8,'Shirt','shirt','variable','draft')`},
		{db, `INSERT INTO commerce.product_variants(id,product_id) VALUES(9,8)`},
		{db, `INSERT INTO commerce.collections(id,title,mode) VALUES(37,'Mugs','manual'),(38,'Shirts','manual')`},
		{peerDB, `INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(70,'Theirs','theirs','variable','active')`},
		{peerDB, `INSERT INTO commerce.product_variants(id,product_id) VALUES(72,70)`},
		{peerDB, `INSERT INTO commerce.collections(id,title,mode) VALUES(71,'Theirs','manual')`},
	} {
		if _, err := seed.db.Exec(ctx, seed.sql); err != nil {
			t.Fatal(err)
		}
	}
	var connections int
	if err := db.QueryRow(ctx, `SELECT (to_regclass('woo_connections') IS NOT NULL)::int`).Scan(&connections); err != nil || connections != 0 {
		t.Fatalf("the stores must have no connection: %d %v", connections, err)
	}
	validate := func(r DiscountRules) error {
		t.Helper()
		refs, err := readCatalogReferences(ctx, sqlc.New(db), store, &r)
		if err != nil {
			t.Fatal(err)
		}
		return validateReferences(&r, &DiscountRules{}, refs)
	}
	for name, r := range map[string]DiscountRules{
		"no references":           {Benefit: "discount"},
		"collections":             {Benefit: "discount", CollectionIDs: []int64{37}, ExcludedCollectionIDs: []int64{38}},
		"simple gift":             {Benefit: "free_gift", GiftProductID: 7, GiftQuantity: 2, CollectionIDs: []int64{38}},
		"variant gift":            {Benefit: "free_gift", GiftProductID: 9, GiftQuantity: 1},
		"buy x get y collections": {Benefit: "buy_x_get_y", BuyXGetY: &DiscountBuyXGetY{Get: "collections", GetCollectionIDs: []int64{37}}},
	} {
		if err := validate(r); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, r := range map[string]DiscountRules{
		"missing gift":                  {Benefit: "free_gift", GiftProductID: 404, GiftQuantity: 1},
		"another store's gift":          {Benefit: "free_gift", GiftProductID: 70, GiftQuantity: 1},
		"another store's variant":       {Benefit: "free_gift", GiftProductID: 72, GiftQuantity: 1},
		"a gift that needs a variant":   {Benefit: "free_gift", GiftProductID: 8, GiftQuantity: 1},
		"missing collection":            {Benefit: "discount", CollectionIDs: []int64{37, 404}},
		"another store's collection":    {Benefit: "discount", ExcludedCollectionIDs: []int64{71}},
		"another store's get":           {Benefit: "buy_x_get_y", BuyXGetY: &DiscountBuyXGetY{Get: "collections", GetCollectionIDs: []int64{71}}},
		"existing collection, bad gift": {Benefit: "free_gift", GiftProductID: 70, GiftQuantity: 1, CollectionIDs: []int64{37}},
	} {
		var refused *adminerr.Error
		if err := validate(r); !errors.As(err, &refused) || refused.Status != 400 || refused.Code != "discount_invalid" {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A reference the discount already had is not checked again: it stays although the collection is gone.
	kept := DiscountRules{Benefit: "discount", CollectionIDs: []int64{404}}
	refs, err := readCatalogReferences(ctx, sqlc.New(db), store, &kept)
	if err != nil || validateReferences(&kept, &DiscountRules{CollectionIDs: []int64{404}}, refs) != nil {
		t.Fatalf("an unchanged reference was refused: %v", err)
	}
}
