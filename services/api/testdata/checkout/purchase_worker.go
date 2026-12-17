package checkout

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/netip"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/api/internal/modules/purchases"
	ledger "tabcommerce.io/domain/payments"
	"tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/wake"
)

// RenewalScheduler uses the production renewal and recovery loops. The peer
// supplies only test-mode Stripe replies. Interrupt runs after the native
// transaction commits, before Payments records the returned receipt.
func RenewalScheduler(db *pgxpool.Pool, jobs netip.AddrPort, key ed25519.PublicKey, peer http.RoundTripper, interrupt func(string), scheduler *wake.Scheduler) error {
	relay := paymentledger.NativeCheckoutRelay(db, jobs)
	native := func(ctx context.Context, d paymentledger.CheckoutDispatch) (paymentledger.CheckoutObservation, error) {
		result, err := relay(ctx, d)
		if err == nil {
			switch d.Work.Action {
			case ledger.Prepare:
				interrupt("reserve")
			case ledger.SettlePaid:
				interrupt("settle")
			}
		}
		return result, err
	}
	resolve := func(ctx context.Context, m payments.Merchant) (paymentledger.CheckoutProvider, error) {
		return ShopperStripe(ctx, m, peer)
	}
	d := paymentledger.CheckoutDriver{DB: db, JobsVerifyKey: key, Native: native, Provider: paymentledger.PurchaseProviderAuthority(db, resolve, "")}
	if err := d.RegisterServicing(scheduler); err != nil {
		return err
	}
	return d.RegisterRenewals(scheduler, key)
}

// PublishRenewalPlan runs the merchant command on the API role.
func PublishRenewalPlan(ctx context.Context, db *pgxpool.Pool, product int64, method string) error {
	_, err := purchases.New(db).Publish(ctx, purchases.Plan{ProductID: product, Market: "us", Currency: "USD", Weeks: 4, Discount: 1000, Shipping: method, Terms: "terms", Enrolling: true})
	return err
}

// ShopperStripe runs a shopper checkout against the same isolated test adapter as renewals.
func ShopperStripe(ctx context.Context, m payments.Merchant, peer http.RoundTripper) (*payments.Stripe, error) {
	if peer == nil || m.Mode != "test" || m.Provider != "stripe" {
		return nil, payments.ErrUnauthorized
	}
	return isolatedAdapter(ctx, isolatedGrant(m), peer)
}
