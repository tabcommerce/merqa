package account

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
)

func TestEmailChangeCannotOutliveItsSession(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	scope := CustomerScope{pgtest.Store(t, db), uuid.New()}
	const old, next, ip = "one@example.test", "two@example.test", "192.0.2.5"
	var code, token string
	var signOut bool
	c := Credentials{DB: db, Key: []byte("isolated-fixture-key-for-account-tests"), Deliver: func(_ context.Context, _ CustomerScope, _, _ string, v string) error { code = v; return nil }, UpdateEmail: func(context.Context, CustomerScope, int64, string, string) error {
		t.Fatal("changed native email after logout")
		return nil
	}}
	c.Lookup = func(ctx context.Context, s CustomerScope, email string, id int64) (NativeIdentity, error) {
		if signOut {
			if err := c.Logout(ctx, s, token); err != nil {
				return NativeIdentity{}, err
			}
		}
		if email == old || id == 7 {
			return NativeIdentity{ID: 7, Email: old}, nil
		}
		return NativeIdentity{}, nil
	}
	if err := c.Request(ctx, scope, old, ip); err != nil {
		t.Fatal(err)
	}
	var err error
	token, err = c.Exchange(ctx, scope, old, code, ip)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.RequestEmailChange(ctx, scope, token, next, ip); err != nil {
		t.Fatal(err)
	}
	signOut = true
	if err = c.ConfirmEmailChange(ctx, scope, token, next, code, ip); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("revoked confirmation: %v", err)
	}
}
