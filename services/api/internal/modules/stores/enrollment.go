package stores

import (
	"context"
	"encoding/hex"
	"net/url"

	"github.com/google/uuid"

	"tabcommerce.io/domain/commerce/nativesource"
)

// PaymentEnrollmentSource names what a payment account is bound to: the store's own source (the one value
// all of its rows are written under) and the host shoppers pay on. It reads only local routing facts; a
// store whose storefront is not live on HTTPS has no host to bind and answers ErrNotFound.
func (s *Service) PaymentEnrollmentSource(ctx context.Context, store uuid.UUID) (string, string, error) {
	live, err := s.LiveStorefrontURL(ctx, store)
	if err != nil {
		return "", "", err
	}
	u, err := url.Parse(live)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Port() != "" {
		return "", "", ErrNotFound
	}
	return hex.EncodeToString(nativesource.OriginKey(store)), u.Hostname(), nil
}
