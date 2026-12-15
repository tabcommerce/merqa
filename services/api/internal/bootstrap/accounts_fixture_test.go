package bootstrap

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules"
	"tabcommerce.io/api/internal/modules/accounts"
)

// signUpVerified is an account that can sign in. The instance takes one
// sign-up, its owner's, with the setup token; everyone after that is invited.
// Tests that need several accounts and no setup get them created directly.
func signUpVerified(ctx context.Context, m *modules.Services, db *pgxpool.Pool, name, email, password string, setupToken ...string) (accounts.User, accounts.Session, error) {
	user, session, err := m.Accounts.SignUp(ctx, name, email, password, setupToken...)
	if len(setupToken) > 0 || !errors.Is(err, accounts.ErrRegistrationClosed) && !errors.Is(err, accounts.ErrSetupTokenUnconfigured) {
		return user, session, err
	}
	hash, err := accounts.HashPassword(password)
	if err != nil {
		return accounts.User{}, accounts.Session{}, err
	}
	if _, err = db.Exec(ctx, `INSERT INTO users(email,name,password_hash,email_verified_at) VALUES($1,$2,$3,now())`, accounts.NormalizeEmail(email), name, hash); err != nil {
		return accounts.User{}, accounts.Session{}, err
	}
	return m.Accounts.SignIn(ctx, email, password)
}
