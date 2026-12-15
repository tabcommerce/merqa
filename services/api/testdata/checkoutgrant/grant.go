// Package checkoutgrant installs a bound, selected grant in an isolated test database.
package checkoutgrant

import (
	"encoding/hex"
	"tabcommerce.io/domain/commerce/nativesource"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	domain "tabcommerce.io/domain/payments"
)

func Select(t *testing.T, db *pgxpool.Pool, a *domain.CheckoutIntent) {
	t.Helper()
	if a.Source == "" {
		a.Source = hex.EncodeToString(nativesource.OriginKey(a.Store))
	}
	_, err := db.Exec(t.Context(), `INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed,checkout_selection)
 VALUES($1,$2,$3,$4,$5,'fixture','selected') ON CONFLICT(provider,mode,generation) DO NOTHING`, a.Provider, a.Mode, a.ConnectionGeneration, a.Source, a.Merchant)
	if err != nil {
		t.Fatal(err)
	}
}
