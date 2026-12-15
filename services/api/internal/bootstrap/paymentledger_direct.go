package bootstrap

import (
	"context"
	"net/http"
	"time"

	"tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/platform/payments"
)

// Direct merchant credentials have no platform Connect/PayPal subscription.
func registerPaymentCallbacks(*http.ServeMux, func(context.Context, paymentledger.ProviderNotice) error) error {
	return nil
}

func originalRefundProvider(ctx context.Context, grant payments.Grant, _ func(context.Context, string) (string, error)) (paymentledger.RefundProvider, error) {
	if grant.Provider == "paypal" {
		p, err := payments.NewPayPalDirect(ctx, grant.Merchant, grant.Credential, nil)
		if err != nil {
			return nil, err
		}
		return p.WithStorefront(grant.VerifiedHost)
	}
	return payments.NewStripeRestricted(ctx, grant.Merchant, grant.Credential, nil)
}

// No provider notice reaches an OSS process, so none has a confirming read.
func deauthorizationCheck(paymentledger.ProviderNotice) (string, func(context.Context) (bool, error)) {
	return "", nil
}

// A restricted key does not run out; no OSS grant is renewable.
func renewOriginalGrant(context.Context, payments.Grant) (payments.Grant, time.Duration, error) {
	return payments.Grant{}, 0, payments.ErrUnknown
}
