package account

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

func (c *Credentials) RequestEmailChange(ctx context.Context, s CustomerScope, token, raw, ip string) error {
	if strings.HasPrefix(token, samplePrefix) {
		return ErrSignedOut
	}
	if c.UpdateEmail == nil || c.Deliver == nil {
		return errAuthority
	}
	email := emailKey(raw)
	if email == "" {
		return ErrInvalidEmail
	}
	identity, err := c.Resolve(ctx, s, token)
	if err != nil {
		return err
	}
	now := c.now()
	if err = c.admit(ctx, s, c.digest(s, "email", email), ip, true, now); err != nil {
		return err
	}
	target, err := c.Lookup(ctx, s, email, 0)
	if err != nil {
		return err
	}
	if target.ID != 0 || target.Staff {
		return ErrInvalidEmail
	}
	return c.issue(ctx, s, c.digest(s, "change", token), email, identity.ID, now)
}

func (c *Credentials) ConfirmEmailChange(ctx context.Context, s CustomerScope, token, raw, code, ip string) error {
	if strings.HasPrefix(token, samplePrefix) {
		return ErrSignedOut
	}
	if c.UpdateEmail == nil {
		return errAuthority
	}
	email := emailKey(raw)
	if email == "" {
		return ErrInvalidEmail
	}
	identity, err := c.Resolve(ctx, s, token)
	if err != nil {
		return err
	}
	id, err := c.consume(ctx, s, c.digest(s, "change", token), email, code, ip)
	if err != nil {
		return err
	}
	if id != identity.ID {
		return ErrInvalidCode
	}
	// Revoke before the external conditional write: even an ambiguous native
	// response must not leave sessions for the old address alive.
	if err := pgx.BeginFunc(ctx, c.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if e := q.LockCustomerSignins(ctx); e != nil {
			return e
		}
		n, e := q.EndCustomerAccountSession(ctx, sqlc.EndCustomerAccountSessionParams{SourceID: s.Source, SessionHash: c.digest(s, "session", token)})
		if e != nil {
			return e
		}
		if n == 0 {
			return ErrSignedOut
		}
		return q.RevokeCustomerAccountSessions(ctx, sqlc.RevokeCustomerAccountSessionsParams{SourceID: s.Source, CustomerID: id})
	}); err != nil {
		return err
	}
	return c.UpdateEmail(ctx, s, id, identity.Email, email)
}
