// Package checkout wires the dedicated payment process with the test's explicit Storefront verifier.
package checkout

import (
	"context"
	"crypto/ed25519"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"net/netip"
	routes "tabcommerce.io/api/internal/http/routes/paymentledger"
	"tabcommerce.io/api/internal/modules/paymentledger"
	domain "tabcommerce.io/domain/payments"
	"tabcommerce.io/platform/payments"
)

func Payments(db *pgxpool.Pool, verifier ed25519.PublicKey, jobs netip.AddrPort, merchant payments.Merchant, gateway paymentledger.CheckoutProvider) http.Handler {
	return paymentsHandler(db, verifier, jobs, func(_ context.Context, m payments.Merchant) (paymentledger.CheckoutProvider, error) {
		if m != merchant {
			return nil, payments.ErrUnauthorized
		}
		return gateway, nil
	})
}

func paymentsHandler(db *pgxpool.Pool, verifier ed25519.PublicKey, jobs netip.AddrPort, resolve func(context.Context, payments.Merchant) (paymentledger.CheckoutProvider, error)) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("POST "+domain.CheckoutPath, routes.CheckoutHandler{Driver: paymentledger.CheckoutDriver{DB: db, Native: paymentledger.NativeCheckoutRelay(db, jobs)}, Storefront: verifier, ProviderWithMethod: func(method string) paymentledger.CheckoutAuthority {
		return paymentledger.PurchaseProviderAuthority(db, resolve, method)
	}})
	return mux
}
