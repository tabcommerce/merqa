package marketpricing

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

func TestCatalogRejectsUnknownTargetAtomically(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	store := pgtest.Store(t, db)
	router := nativeRouter(t)
	version := uuid.New()
	if _, err := db.Exec(ctx, `INSERT INTO commerce.catalog_settings(version,catalogs)
		VALUES ($1,'[{"id":"retail","currency":"EUR","currency_decimals":2}]')`, version); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind)
		VALUES (10,'Tea','tea','active','simple')`); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/catalogs/retail/prices"
	resp := do(router, store, http.MethodPut, path, `{"expected_version":"`+version.String()+`","prices":[{"product_id":10,"price":"1.25"},{"product_id":99,"price":"3.50"}]}`)
	if resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("mixed catalog patch: %d %s", resp.Code, resp.Body)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.catalog_prices`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial write: %d, %v", count, err)
	}
}
