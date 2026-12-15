package developer

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/platform/pgtest"
)

func fixture(t *testing.T) (*Service, *pgxpool.Pool, uuid.UUID, uuid.UUID, *time.Time) {
	t.Helper()
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	user := uuid.New()
	_, err := pool.Exec(context.Background(), `INSERT INTO users (id,email,name,password_hash) VALUES ($1,$2,'Developer test','not a password')`, user, user.String()+"@example.test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, user) })
	_, err = pool.Exec(context.Background(), `INSERT INTO memberships(user_id,role) VALUES ($1,'owner')`, user)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	return New(Deps{DB: pool, Now: func() time.Time { return now }}), pool, user, store, &now
}
func approved(t *testing.T, s *Service, user, store uuid.UUID, now *time.Time) Tokens {
	t.Helper()
	ctx := context.Background()
	a, err := s.Start(ctx, "Test laptop", []string{"theme.read", "theme.write", "theme.preview"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Decide(ctx, user, store, a.UserCode, true); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(6 * time.Second)
	tokens, err := s.Poll(ctx, a.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}
	return tokens
}
func TestDeveloperDeviceAuthorizationLifecycle(t *testing.T) {
	s, pool, user, store, now := fixture(t)
	ctx := context.Background()
	a, err := s.Start(ctx, "Test laptop", []string{"theme.read"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Poll(ctx, a.DeviceCode); !errors.Is(err, ErrPending) {
		t.Fatalf("pending: %v", err)
	}
	if _, err = s.Poll(ctx, a.DeviceCode); !errors.Is(err, ErrSlowDown) {
		t.Fatalf("poll budget: %v", err)
	}
	if err = s.Decide(ctx, uuid.New(), store, a.UserCode, true); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("nonmember: %v", err)
	}
	if err = s.Decide(ctx, user, store, a.UserCode, true); err != nil {
		t.Fatal(err)
	}
	if err = s.Decide(ctx, user, store, a.UserCode, true); !errors.Is(err, ErrClosed) {
		t.Fatalf("user code replay: %v", err)
	}
	*now = now.Add(11 * time.Second)
	tokens, err := s.Poll(ctx, a.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := s.Authorize(ctx, tokens.AccessToken, "theme.read")
	if err != nil || identity.StoreID != store || identity.UserID != user {
		t.Fatalf("identity: %+v %v", identity, err)
	}
	if _, err = s.Authorize(ctx, tokens.AccessToken, "theme.publish"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("scope escalation: %v", err)
	}
	*now = now.Add(11 * time.Second)
	if _, err = s.Poll(ctx, a.DeviceCode); !errors.Is(err, ErrClosed) {
		t.Fatalf("exchange replay: %v", err)
	}
	var raw bool
	if err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM developer_grants WHERE access_hash=$1 OR refresh_hash=$2)`, []byte(tokens.AccessToken), []byte(tokens.RefreshToken)).Scan(&raw); err != nil || raw {
		t.Fatalf("stored plaintext: %v %v", raw, err)
	}
	next, err := s.Refresh(ctx, tokens.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Authorize(ctx, tokens.AccessToken, "theme.read"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("old access: %v", err)
	}
	if _, err = s.Refresh(ctx, tokens.RefreshToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("refresh replay: %v", err)
	}
	if _, err = s.Authorize(ctx, next.AccessToken, "theme.read"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("replayed family survives: %v", err)
	}
	for _, deny := range []bool{true, false} {
		attempt, err := s.Start(ctx, "expiry", []string{"theme.read"})
		if err != nil {
			t.Fatal(err)
		}
		if deny {
			if err = s.Decide(ctx, user, store, attempt.UserCode, false); err != nil {
				t.Fatal(err)
			}
		} else {
			*now = now.Add(11 * time.Minute)
		}
		if _, err = s.Poll(ctx, attempt.DeviceCode); !errors.Is(err, ErrClosed) {
			t.Fatalf("denied/expired: %v", err)
		}
	}
}

func TestDenyWithoutStore(t *testing.T) {
	s, pool, _, _, _ := fixture(t)
	ctx := context.Background()
	storelessUser := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id,email,name,password_hash) VALUES ($1,$2,'Storeless user','not a password')`, storelessUser, storelessUser.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, storelessUser) })
	attempt, err := s.Start(ctx, "Untrusted laptop", []string{"theme.read"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Decide(ctx, storelessUser, uuid.Nil, attempt.UserCode, false); err != nil {
		t.Fatalf("deny without store failed: %v", err)
	}
	if _, err = s.Poll(ctx, attempt.DeviceCode); !errors.Is(err, ErrClosed) {
		t.Fatalf("denied attempt poll = %v, want ErrClosed", err)
	}
}
func TestThemeDeviceRevocation(t *testing.T) {
	s, pool, user, store, now := fixture(t)
	ctx := context.Background()
	token := approved(t, s, user, store, now)
	if err := s.Revoke(ctx, uuid.New(), token.DeviceID); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("cross-user revoke: %v", err)
	}
	if err := s.Revoke(ctx, user, token.DeviceID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authorize(ctx, token.AccessToken, "theme.read"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked access: %v", err)
	}
	if _, err := s.Refresh(ctx, token.RefreshToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked refresh: %v", err)
	}
	token = approved(t, s, user, store, now)
	if _, err := pool.Exec(ctx, `DELETE FROM memberships WHERE user_id=$1`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authorize(ctx, token.AccessToken, "theme.read"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("removed membership: %v", err)
	}
}
func TestThemeConcurrentRefreshClosesReplayedFamily(t *testing.T) {
	s, _, user, store, now := fixture(t)
	ctx := context.Background()
	token := approved(t, s, user, store, now)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := s.Refresh(ctx, token.RefreshToken); results <- err }()
	}
	wg.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
		} else if !errors.Is(err, ErrUnauthorized) {
			t.Fatal(err)
		}
	}
	if success != 1 {
		t.Fatalf("refresh winners=%d", success)
	}
	devices, err := s.Devices(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || !devices[0].Revoked {
		t.Fatalf("replay must revoke device: %+v", devices)
	}
}

func TestDeveloperAuthorizationUsesOneDatabaseConnection(t *testing.T) {
	s, pool, user, store, now := fixture(t)
	config := pool.Config().Copy()
	config.MaxConns = 1
	single, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer single.Close()
	s.deps.DB = single
	// A second connection would never come, so any budget catches the
	// deadlock; 10 s leaves room for a loaded run against a remote database.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	attempt, err := s.Start(ctx, "Single connection", []string{"theme.read"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Decide(ctx, user, store, attempt.UserCode, true); err != nil {
		t.Fatalf("approval must not acquire a second connection: %v", err)
	}
	*now = now.Add(6 * time.Second)
	token, err := s.Poll(ctx, attempt.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Refresh(ctx, token.RefreshToken); err != nil {
		t.Fatal(err)
	}
}

func TestDeveloperAttemptCapacityAndExpiry(t *testing.T) {
	s, pool, _, _, now := fixture(t)
	ctx := context.Background()
	name := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO developer_attempts(device_hash,user_code_hash,device_name,scopes,expires_at,next_poll_at) SELECT decode(md5($1||n::text)||md5(n::text||$1),'hex'),decode(md5(n::text||$1)||md5($1||n::text),'hex'),$1,ARRAY['theme.read'],$2,$3 FROM generate_series(1,$4::int) n`, name, now.Add(time.Minute), *now, MaxPendingAttempts); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM developer_attempts WHERE device_name=$1`, name) })
	if _, err := s.Start(ctx, name, []string{"theme.read"}); !errors.Is(err, ErrSlowDown) {
		t.Fatalf("unbounded pending attempts: %v", err)
	}
	*now = now.Add(20 * time.Minute)
	if _, err := s.Start(ctx, name, []string{"theme.read"}); err != nil {
		t.Fatalf("expired attempts prevented recovery: %v", err)
	}
}

func TestDeveloperTokenAbsoluteExpiry(t *testing.T) {
	s, _, user, store, now := fixture(t)
	ctx := context.Background()
	token := approved(t, s, user, store, now)
	*now = now.Add(16 * time.Minute)
	if _, err := s.Authorize(ctx, token.AccessToken, "theme.read"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expired access: %v", err)
	}
	next, err := s.Refresh(ctx, token.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(30 * 24 * time.Hour)
	if _, err = s.Refresh(ctx, next.RefreshToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("refresh extended absolute deadline: %v", err)
	}
}
