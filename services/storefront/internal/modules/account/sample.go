package account

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

const samplePrefix = platformSessionPrefix + "sample."

func (c *Credentials) sampleEnabled(ctx context.Context) error {
	settings, err := sqlc.New(c.DB).StorePaymentMethods(ctx)
	if err != nil {
		return err
	}
	if !settings.SamplePayment {
		return ErrSignedOut
	}
	return nil
}

// SampleSession never accepts a caller's choice of identity. A real account
// still requires its normal email challenge, even in a private sample store.
func (s *Service) SampleSession(ctx context.Context, v Visit) (*storeapi.SignIn, error) {
	c, err := s.resolve(ctx, v)
	if err != nil {
		return nil, err
	}
	b := c.native
	if err = b.sampleEnabled(ctx); err != nil {
		return nil, err
	}
	if v.Session != "" {
		existing, err := b.Resolve(ctx, b.scope, v.Session)
		if err == nil {
			return &storeapi.SignIn{Customer: existing.Profile}, nil
		}
		if !errors.Is(err, ErrSignedOut) {
			return nil, err
		}
	}
	email := "sample-" + uuid.NewString() + "@example.invalid"
	addr := b.digest(b.scope, "email", email)
	now := b.now()
	if err = b.admit(ctx, b.scope, addr, v.Shopper.IP, true, now); err != nil {
		return nil, err
	}
	id, err := b.createOnce(ctx, b.scope, email)
	if err != nil {
		return nil, err
	}
	expires := now.Add(time.Hour)
	token, err := b.openSession(ctx, b.scope, id.ID, addr, samplePrefix, expires)
	if err != nil {
		return nil, err
	}
	return &storeapi.SignIn{Session: token, Expires: expires.Unix(), Customer: id.Profile}, nil
}
