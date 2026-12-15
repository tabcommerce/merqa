package bootstrap

import (
	"bytes"
	"testing"
)

// priceDecimals is the version of the store_price_decimals migration, recomputeJIT of recompute_without_jit.
const (
	priceDecimals = 20
	recomputeJIT  = 21
)

// R2-1: a store set up by the previous release named its currency and no decimal places. The upgrade
// fills them in: the places its default market already carries, else the currency's ISO 4217 places.
func TestUpgradeFillsStorePriceDecimals(t *testing.T) {
	for name, c := range map[string]struct{ settings, markets, want string }{
		"two places":                         {`(currency) VALUES ('EUR')`, ``, `2`},
		"no minor unit":                      {`(currency) VALUES ('JPY')`, ``, `0`},
		"three places":                       {`(currency) VALUES ('KWD')`, ``, `3`},
		"the default market's places":        {`(currency) VALUES ('JPY')`, `[{"id":"jp","primary":true,"currency":"JPY","currency_decimals":2},{"id":"us","primary":false,"currency":"USD","currency_decimals":3}]`, `2`},
		"a market of another currency":       {`(currency) VALUES ('JPY')`, `[{"id":"eu","primary":true,"currency":"EUR","currency_decimals":2}]`, `0`},
		"places the owner chose stay":        {`(currency,price_decimals) VALUES ('EUR',4)`, ``, `4`},
		"a row without a currency stays":     {`(base_country) VALUES ('DE')`, ``, `NULL`},
		"a store without a settings row yet": {``, ``, ``},
	} {
		t.Run(name, func(t *testing.T) {
			db, dir, _ := upgradeDB(t)
			t.Setenv("MIGRATIONS_DIR", through(t, dir, priceDecimals-1))
			up(t)
			if c.settings != "" {
				run(t, db, `INSERT INTO commerce.store_settings`+c.settings)
			}
			if c.markets != "" {
				run(t, db, `INSERT INTO public.store_markets(markets) VALUES ($1::jsonb)`, c.markets)
			}
			t.Setenv("MIGRATIONS_DIR", through(t, dir, priceDecimals))
			up(t)
			if c.settings == "" {
				holds(t, db, "no row appears", `SELECT count(*) = 0 FROM commerce.store_settings`)
				return
			}
			holds(t, db, "price_decimals is "+c.want, `SELECT price_decimals IS NOT DISTINCT FROM `+c.want+`::smallint FROM commerce.store_settings`)
		})
	}
}

// R2-2: the membership function runs without JIT whatever the session says, and keeps its plan setting.
func TestUpgradeTurnsJITOffForCollectionRecompute(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, recomputeJIT))
	up(t)
	holds(t, db, "the function carries both settings", `SELECT proconfig @> ARRAY['jit=off','plan_cache_mode=force_custom_plan']
		FROM pg_proc WHERE oid = 'commerce.recompute_collection_members(bigint[],bigint[],uuid)'::regprocedure`)
}

// Rolling both migrations back returns the previous release's schema.
func TestDowngradeRestoresTheSchemaBeforePriceDecimals(t *testing.T) {
	old, dir, oldDSN := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, priceDecimals-1))
	up(t)
	want := schemaDump(t, oldDSN)
	old.Close()

	_, dir, dsn := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, recomputeJIT))
	up(t)
	if err := Run([]string{"down", "2"}); err != nil {
		t.Fatal(err)
	}
	if got := schemaDump(t, dsn); !bytes.Equal(want, got) {
		t.Fatalf("schema after down differs from the previous release (%d and %d bytes)", len(want), len(got))
	}
}

// stockStatus is the version of the stock_status_required migration.
const stockStatus = 22

// Products made through the API by the previous release have no stock status, and an import may have
// stored a source's own word. The upgrade gives each the status its tracked quantity means, in stock
// when it tracks none, and afterwards the columns take nothing else.
func TestUpgradeSettlesEveryStockStatus(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, stockStatus-1))
	up(t)
	run(t, db, `INSERT INTO commerce.products(id,title,slug,status,product_kind,manage_stock,backorders,stock_status) VALUES
		(1,'untracked','p1','active','simple',NULL,NULL,NULL),
		(2,'tracked with stock','p2','active','simple',true,'no',NULL),
		(3,'tracked, none','p3','active','simple',true,NULL,NULL),
		(4,'tracked, no balance row','p4','active','simple',true,'no',NULL),
		(5,'tracked, backorders','p5','active','simple',true,'notify',''),
		(6,'a source word','p6','active','simple',false,NULL,'preorder'),
		(7,'already out','p7','active','simple',false,NULL,'outofstock'),
		(8,'tracked, stale but valid','p8','active','simple',true,'no','instock'),
		(9,'variable','p9','active','variable',NULL,NULL,NULL)`)
	run(t, db, `INSERT INTO commerce.product_variants(id,product_id,manage_stock,backorders,stock_status) VALUES
		(91,9,NULL,NULL,NULL),(92,9,true,'no',NULL),(93,9,true,'yes',NULL),(94,9,true,NULL,''),(95,9,false,NULL,'onbackorder')`)
	run(t, db, `INSERT INTO commerce.stock_locations(location_id,rank,name) VALUES (0,0,'Unassigned'),(1,1,'Shop') ON CONFLICT DO NOTHING`)
	run(t, db, `INSERT INTO commerce.stock_owners(owner_id) VALUES (2),(3),(5),(8),(92),(93),(94)`)
	run(t, db, `INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES (2,1,4),(2,0,-1),(3,1,0),(5,0,-2),(8,1,0),(92,1,7),(93,1,0)`)
	versions := `SELECT coalesce(sum(version),0) FROM (SELECT version FROM commerce.products UNION ALL SELECT version FROM commerce.product_variants) v`
	var before, after int64
	if err := db.QueryRow(t.Context(), versions).Scan(&before); err != nil {
		t.Fatal(err)
	}

	t.Setenv("MIGRATIONS_DIR", through(t, dir, stockStatus))
	up(t)
	holds(t, db, "every product has its status", `SELECT array_agg(stock_status ORDER BY id) =
		ARRAY['instock','instock','outofstock','outofstock','onbackorder','instock','outofstock','instock','instock'] FROM commerce.products`)
	holds(t, db, "every variant has its status", `SELECT array_agg(stock_status ORDER BY id) =
		ARRAY['instock','instock','onbackorder','outofstock','onbackorder'] FROM commerce.product_variants`)
	if err := db.QueryRow(t.Context(), versions).Scan(&after); err != nil || after != before {
		t.Fatalf("row versions moved from %d to %d: %v", before, after, err)
	}
	run(t, db, `INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES (10,'new','p10','draft','simple')`)
	run(t, db, `INSERT INTO commerce.product_variants(id,product_id) VALUES (96,9)`)
	holds(t, db, "a row that names no status is in stock", `SELECT (SELECT stock_status FROM commerce.products WHERE id=10)='instock'
		AND (SELECT stock_status FROM commerce.product_variants WHERE id=96)='instock'`)
	for _, stmt := range []string{
		`UPDATE commerce.products SET stock_status=NULL WHERE id=1`,
		`UPDATE commerce.products SET stock_status='preorder' WHERE id=1`,
		`UPDATE commerce.product_variants SET stock_status=NULL WHERE id=91`,
		`UPDATE commerce.product_variants SET stock_status='' WHERE id=91`,
	} {
		if _, err := db.Exec(t.Context(), stmt); err == nil {
			t.Errorf("accepted: %s", stmt)
		}
	}
}

func TestDowngradeRestoresTheSchemaBeforeRequiredStockStatus(t *testing.T) {
	old, dir, oldDSN := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, stockStatus-1))
	up(t)
	want := schemaDump(t, oldDSN)
	old.Close()

	_, dir, dsn := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, stockStatus))
	up(t)
	if err := Run([]string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	if got := schemaDump(t, dsn); !bytes.Equal(want, got) {
		t.Fatalf("schema after down differs from the previous release (%d and %d bytes)", len(want), len(got))
	}
}
