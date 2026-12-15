package bootstrap

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"log/slog"
	"tabcommerce.io/api/internal/modules/developer"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestDeveloperCurrentRoleAndExitBoundary(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	now := time.Now()
	m := NewModules(&svc.ServiceContext{DB: db, Now: func() time.Time { return now }, Logger: slog.Default(), Config: svc.Config{PreviewOrigin: "https://{token}.preview.test"}})
	user, _, err := signUpVerified(ctx, m, db, "Developer employee", uuid.NewString()+"@example.test", "long-test-password")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec(ctx, `DELETE FROM users WHERE id=$1`, user.ID) })
	store := pgtest.Store(t, db)
	if _, err = db.Exec(ctx, `INSERT INTO team_members(user_id,role) VALUES($1,'staff')`, user.ID); err != nil {
		t.Fatal(err)
	}
	a, err := m.Developer.Start(ctx, "Role test", []string{"theme.read", "theme.write", "theme.publish"})
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Developer.Decide(ctx, user.ID, store, a.UserCode, true); !errors.Is(err, developer.ErrUnauthorized) {
		t.Fatalf("staff escalated: %v", err)
	}
	if _, err = db.Exec(ctx, `UPDATE team_members SET role='developer' WHERE user_id=$1`, user.ID); err != nil {
		t.Fatal(err)
	}
	if err = m.Developer.Decide(ctx, user.ID, store, a.UserCode, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Second)
	tokens, err := m.Developer.Poll(ctx, a.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Developer.Authorize(ctx, tokens.AccessToken, "theme.publish"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `UPDATE team_members SET role='staff' WHERE user_id=$1`, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Developer.Authorize(ctx, tokens.AccessToken, "theme.publish"); !errors.Is(err, developer.ErrUnauthorized) {
		t.Fatalf("stale role retained publication: %v", err)
	}
	if _, err = m.Developer.Authorize(ctx, tokens.AccessToken, "theme.read"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO store_exit(singleton) VALUES (true)`); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Developer.Authorize(ctx, tokens.AccessToken, "theme.read"); !errors.Is(err, developer.ErrUnauthorized) {
		t.Fatalf("exiting store: %v", err)
	}
	if _, err = m.Developer.Refresh(ctx, tokens.RefreshToken); !errors.Is(err, developer.ErrUnauthorized) {
		t.Fatalf("exiting store refreshed: %v", err)
	}
}
