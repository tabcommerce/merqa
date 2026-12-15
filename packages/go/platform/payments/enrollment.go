package payments

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"time"

	"tabcommerce.io/platform/sealedbox"
)

type RestrictedEnrollment struct {
	Key       *sealedbox.PrivateKey
	Transport http.RoundTripper
}

func (p RestrictedEnrollment) Start(_ context.Context, m Merchant, _ string, _ bool) (string, error) {
	if p.Key == nil || !m.valid() || m.Provider != "stripe" || !reference(m.Account, "acct_") {
		return "", ErrInvalid
	}
	return "", nil
}

func (p RestrictedEnrollment) Verify(ctx context.Context, m Merchant, _ string, state, proof string) (Grant, time.Duration, error) {
	if _, err := p.Start(ctx, m, state, false); err != nil {
		return Grant{}, 0, err
	}
	if len(proof) > 4096 || state == "" {
		return Grant{}, 0, ErrInvalid
	}
	box, err := base64.StdEncoding.Strict().DecodeString(proof)
	if err != nil {
		return Grant{}, 0, ErrInvalid
	}
	raw, err := p.Key.Open(box)
	var envelope struct{ State, Key string }
	if err != nil || json.Unmarshal(raw, &envelope) != nil || envelope.State != state {
		return Grant{}, 0, ErrUnauthorized
	}
	if _, err = NewStripeRestricted(ctx, m, envelope.Key, p.Transport); err != nil {
		return Grant{}, 0, err
	}
	return Grant{Merchant: m, Credential: envelope.Key}, 0, nil
}
