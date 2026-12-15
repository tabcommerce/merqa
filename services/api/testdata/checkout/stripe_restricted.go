package checkout

import (
	"context"
	"net/http"
	"tabcommerce.io/platform/payments"
)

func isolatedGrant(m payments.Merchant) payments.Grant {
	return payments.Grant{Merchant: m, Credential: "rk_test_isolated"}
}
func isolatedAdapter(ctx context.Context, g payments.Grant, transport http.RoundTripper) (*payments.Stripe, error) {
	return payments.NewStripeRestricted(ctx, g.Merchant, g.Credential, transport)
}
