package developer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

// A device token grants an employee no more than the Admin would: a revision
// preview needs themes.write (Admin createPreviewSession) and the market list
// needs markets.read (Admin getMarkets), whatever scopes the device holds.
func TestDeveloperGrantsMatchAdminPolicy(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	employee := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id,email,name,password_hash) VALUES ($1,$2,'Employee','not a password')`, employee, employee.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, employee) })
	permissions := []string{"themes.read", "themes.write", "markets.read"}
	now := time.Now().UTC()
	s := New(Deps{DB: pool, Now: func() time.Time { return now }, ResolveMember: func(_ context.Context, _ sqlc.DBTX, user, storeID uuid.UUID) (accounts.Access, error) {
		return accounts.Access{UserID: user, StoreID: storeID, Role: "designer", Permissions: permissions}, nil
	}})
	a, err := s.Start(ctx, "Employee laptop", []string{"theme.read", "theme.preview"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Decide(ctx, employee, store, a.UserCode, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Second)
	tokens, err := s.Poll(ctx, a.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Authorize(ctx, tokens.AccessToken, "theme.preview"); err != nil {
		t.Fatalf("revision preview with themes.write: %v", err)
	}
	if _, err = s.AuthorizePermission(ctx, tokens.AccessToken, "theme.read", "markets.read"); err != nil {
		t.Fatalf("markets with markets.read: %v", err)
	}
	// Permissions are read on every request: a role left with themes.read loses both.
	permissions = []string{"themes.read", "products.read"}
	if _, err = s.Authorize(ctx, tokens.AccessToken, "theme.read"); err != nil {
		t.Fatalf("theme.read: %v", err)
	}
	if _, err = s.Authorize(ctx, tokens.AccessToken, "theme.preview"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revision preview without themes.write: %v", err)
	}
	if _, err = s.AuthorizePermission(ctx, tokens.AccessToken, "theme.read", "markets.read"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("markets without markets.read: %v", err)
	}
	// A staff role never approves a preview device at all.
	b, err := s.Start(ctx, "Staff laptop", []string{"theme.read", "theme.preview"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Decide(ctx, employee, store, b.UserCode, true); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("preview device approved without themes.write: %v", err)
	}
}
