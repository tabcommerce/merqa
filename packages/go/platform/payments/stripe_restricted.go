package payments

import (
	"context"
	"net/http"
)

// NewStripeRestricted verifies the sealed merchant credential before returning
// a direct client. Unlike Connect, no platform header selects its account.
func NewStripeRestricted(ctx context.Context, m Merchant, key string, transport http.RoundTripper) (*Stripe, error) {
	if !m.valid() || m.Provider != "stripe" || !reference(m.Account, "acct_") || !reference(key, "rk_"+m.Mode+"_") {
		return nil, ErrInvalid
	}
	h := http.Header{"Authorization": {"Bearer " + key}, "Stripe-Version": {stripeVersion}}
	var account struct{ ID, Object string }
	if err := exchange(ctx, transport, http.MethodGet, "https://api.stripe.com/v1/account", h.Clone(), nil, &account); err != nil {
		return nil, err
	}
	if account.Object != "account" || account.ID != m.Account {
		return nil, ErrMismatch
	}
	return &Stripe{merchant: m, auth: h, transport: transport}, nil
}
