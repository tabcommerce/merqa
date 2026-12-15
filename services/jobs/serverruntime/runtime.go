package serverruntime

import (
	"context"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	"tabcommerce.io/jobs/internal/bootstrap"
	"tabcommerce.io/jobs/internal/modules/paymentoutbox"
	"tabcommerce.io/platform/riverqueue"
)

func Run(ctx context.Context, ready func(func(context.Context) error), importsRunner ...riverqueue.WooImportRunner) error {
	return bootstrap.RunWorker(ctx, ready, importsRunner...)
}

// PrivateCheckout serves the existing one-shot payment relay on a loopback-only listener.
func PrivateCheckout(pool *pgxpool.Pool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+checkoutwire.CheckoutRelayPath, paymentoutbox.NativeCheckoutHandler(pool))
	return mux
}
