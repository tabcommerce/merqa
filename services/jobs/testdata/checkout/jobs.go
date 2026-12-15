// Package checkout exposes the Jobs native relay to the cross-process checkout test.
package checkout

import (
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	"tabcommerce.io/jobs/internal/modules/paymentoutbox"
)

func Jobs(db *pgxpool.Pool) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("POST "+checkoutwire.CheckoutRelayPath, paymentoutbox.NativeCheckoutHandler(db))
	return mux
}
