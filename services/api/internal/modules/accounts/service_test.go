package accounts

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
)

func newService(t *testing.T) (*Service, *pgxpool.Pool) {
	pool := pgtest.Pool(t)
	pgtest.Store(t, pool)
	return New(Deps{OpenRegistration: true, Mail: &codeMailer{}, DB: pool, Now: func() time.Time { return time.Now().UTC() }}), pool
}

// signUpVerified signs up and enters the emailed code, as open registration requires.
func signUpVerified(t *testing.T, s *Service, name, addr, password string) (User, Session) {
	t.Helper()
	ctx := context.Background()
	if _, _, err := s.SignUp(ctx, name, addr, password); err != nil {
		t.Fatal(err)
	}
	user, session, err := s.VerifyEmail(ctx, addr, s.deps.Mail.(*codeMailer).last(t, "verify"))
	if err != nil {
		t.Fatal(err)
	}
	return user, session
}

// email is unique per test run; the user is deleted (cascading to sessions
// and memberships) at test end.
func email(t *testing.T, pool *pgxpool.Pool) string {
	addr := "Test+" + uuid.NewString() + "@Example.com"
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE email = $1`, NormalizeEmail(addr))
	})
	return addr
}

func TestPasswordHashRoundTrip(t *testing.T) {
	hash, err := hashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := checkPassword(hash, "correct horse battery"); err != nil || !ok {
		t.Fatalf("right password rejected: %v", err)
	}
	if ok, _ := checkPassword(hash, "correct horse battery!"); ok {
		t.Fatal("wrong password accepted")
	}
	other, _ := hashPassword("correct horse battery")
	if other == hash {
		t.Fatal("hashes must be salted")
	}
}

func TestSignUpThenSignInAndOut(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	addr := email(t, pool)

	user, session := signUpVerified(t, s, " Avery ", addr, "a long password")
	if err := s.ConfirmPassword(ctx, session.Token, "a long password"); err != nil {
		t.Fatal(err)
	}
	if err := s.ConfirmPassword(ctx, "bad", "a long password"); err == nil {
		t.Error("unknown session confirmed")
	}
	if user.Email != NormalizeEmail(addr) || user.Name != "Avery" {
		t.Fatalf("user = %+v", user)
	}
	if _, _, err := s.SignUp(ctx, "Again", addr, "another password"); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("duplicate email: %v", err)
	}
	if _, err := s.Resolve(ctx, session.Token, uuid.Nil); err != nil {
		t.Fatalf("fresh session: %v", err)
	}

	if _, _, err := s.SignIn(ctx, addr, "wrong password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	if _, _, err := s.SignIn(ctx, "nobody-"+uuid.NewString()+"@example.com", "a long password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("unknown email: %v", err)
	}
	_, second, err := s.SignIn(ctx, "  "+addr, "a long password")
	if err != nil {
		t.Fatal(err)
	}

	if err := s.SignOut(ctx, session.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Resolve(ctx, session.Token, uuid.Nil); !errors.Is(err, ErrNoSession) {
		t.Fatalf("signed-out session still resolves: %v", err)
	}
	if _, err := s.Resolve(ctx, second.Token, uuid.Nil); err != nil {
		t.Fatalf("other session must survive: %v", err)
	}
	if _, err := s.Resolve(ctx, "forged", uuid.Nil); !errors.Is(err, ErrNoSession) {
		t.Fatalf("forged token: %v", err)
	}
}

// After FreeSignInFailures wrong passwords the account waits longer before
// each further attempt counts. While it waits it answers exactly like an
// unknown email, even to the right password, so a lockout reveals nothing.
func TestLockedAndUnknownAccountsAnswerAlike(t *testing.T) {
	pool := pgtest.Pool(t)
	pgtest.Store(t, pool)
	ctx := context.Background()
	now := time.Now().UTC()
	mail := &codeMailer{}
	s := New(Deps{OpenRegistration: true, Mail: mail, DB: pool, Now: func() time.Time { return now }})
	addr := email(t, pool)
	if _, _, err := s.SignUp(ctx, "Avery", addr, "a long password"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.VerifyEmail(ctx, addr, mail.last(t, "verify")); err != nil {
		t.Fatal(err)
	}
	_, _, unknown := s.SignIn(ctx, "nobody-"+uuid.NewString()+"@example.com", "a long password")
	if !errors.Is(unknown, ErrInvalidCredentials) {
		t.Fatalf("unknown email: %v", unknown)
	}
	alike := func(step string, password string) {
		t.Helper()
		_, session, err := s.SignIn(ctx, addr, password)
		if err != unknown || session.Token != "" {
			t.Fatalf("%s: %v (unknown email: %v)", step, err, unknown)
		}
	}
	for i := range FreeSignInFailures {
		alike(fmt.Sprintf("failure %d", i+1), "wrong password")
	}
	alike("locked, right password", "a long password")
	alike("locked, wrong password", "wrong password")
	now = now.Add(SignInDelay(FreeSignInFailures) + time.Second)
	if _, session, err := s.SignIn(ctx, addr, "a long password"); err != nil || session.Token == "" {
		t.Fatalf("the delay must pass: %v", err)
	}
	// Success starts over; each failure past the free ones waits longer.
	for range FreeSignInFailures {
		alike("failure", "wrong password")
	}
	now = now.Add(SignInDelay(FreeSignInFailures) + time.Second)
	alike("one more failure", "wrong password")
	now = now.Add(SignInDelay(FreeSignInFailures) + time.Second)
	alike("the longer delay holds", "a long password")
	now = now.Add(SignInDelay(FreeSignInFailures + 1))
	if _, session, err := s.SignIn(ctx, addr, "a long password"); err != nil || session.Token == "" {
		t.Fatalf("the longer delay must pass: %v", err)
	}
	if SignInDelay(FreeSignInFailures+1) <= SignInDelay(FreeSignInFailures) || SignInDelay(100) != MaxSignInDelay {
		t.Fatal("delays must grow to the cap")
	}
}

func TestResolveOnlyGrantsMemberStores(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	user, session := signUpVerified(t, s, "Avery", email(t, pool), "a long password")
	mine, theirs := pgtest.Store(t, pool), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO memberships (user_id, role) VALUES ($1, 'owner')`, user.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := s.SetLocale(ctx, user.ID, "fr"); err != nil {
		t.Fatal(err)
	}
	access, err := s.Resolve(ctx, session.Token, mine)
	if err != nil || access.StoreID != mine || access.Locale != "fr" || access.Role != "owner" || access.UserID != user.ID {
		t.Fatalf("own store: %+v %v", access, err)
	}
	access, err = s.Resolve(ctx, session.Token, theirs)
	if err != nil || access.StoreID != uuid.Nil {
		t.Fatalf("another store must not be granted: %+v %v", access, err)
	}
}

func TestSetupSignUpNeedsToken(t *testing.T) {
	for _, tc := range []struct {
		configured, provided string
		want                 error
	}{{"", "", ErrSetupTokenUnconfigured}, {"secret", "", ErrSetupTokenInvalid}, {"secret", "wrong", ErrSetupTokenInvalid}, {"secret", "secret", nil}} {
		db := pgtest.IsolatedPool(t)
		pgtest.Store(t, db)
		s := New(Deps{DB: db, Now: time.Now, SetupToken: tc.configured})
		_, session, err := s.SignUp(context.Background(), "Owner", "owner@example.test", "long password", tc.provided)
		if !errors.Is(err, tc.want) {
			t.Fatalf("error %v want %v", err, tc.want)
		}
		var count int
		db.QueryRow(context.Background(), "SELECT count(*) FROM users").Scan(&count)
		if tc.want != nil && count != 0 {
			t.Fatal("refusal wrote user")
		}
		if tc.want == nil {
			if count != 1 {
				t.Fatal("owner missing")
			}
			if _, err = s.Resolve(context.Background(), session.Token, uuid.Nil); err != nil {
				t.Fatal(err)
			}
		}
	}
}
func TestSetupClosesAfterFirstAccount(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	s := New(Deps{DB: db, Now: time.Now, SetupToken: "secret"})
	ctx := context.Background()
	if _, _, err := s.SignUp(ctx, "Owner", "owner@example.test", "long password", "secret"); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"secret", "wrong", ""} {
		if _, _, err := s.SignUp(ctx, "Other", "other@example.test", "long password", token); !errors.Is(err, ErrRegistrationClosed) {
			t.Fatalf("closed: %v", err)
		}
	}
	if _, _, err := s.SignIn(ctx, "owner@example.test", "long password"); err != nil {
		t.Fatal(err)
	}
}
func TestConcurrentSetupCreatesOneAccount(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	s := New(Deps{DB: db, Now: time.Now, SetupToken: "secret"})
	var wg sync.WaitGroup
	results := make(chan error, 10)
	start := make(chan struct{})
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, _, err := s.SignUp(context.Background(), "Owner", fmt.Sprintf("owner%d@example.test", i), "long password", "secret")
			results <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
		} else if !errors.Is(err, ErrRegistrationClosed) {
			t.Fatal(err)
		}
	}
	var users, sessions int
	db.QueryRow(context.Background(), "SELECT count(*) FROM users").Scan(&users)
	db.QueryRow(context.Background(), "SELECT count(*) FROM sessions").Scan(&sessions)
	if success != 1 || users != 1 || sessions != 1 {
		t.Fatalf("success=%d users=%d sessions=%d", success, users, sessions)
	}
}

// Open registration requires a verified email. Without account mail it
// creates neither an account nor a session, and an unverified user is refused
// by that policy rather than by whether mail works at the moment. Closed
// (setup-token) registration keeps signing the owner in without mail.
func TestOpenSignUpWithoutMailCreatesNoSession(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	ctx := context.Background()
	s := New(Deps{OpenRegistration: true, MultiStore: true, DB: db, Now: time.Now})
	if _, session, err := s.SignUp(ctx, "Owner", "owner@example.test", "a long password"); !errors.Is(err, ErrAccountMail) || session.Token != "" {
		t.Fatalf("open sign-up without mail: %v %q", err, session.Token)
	}
	var users int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil || users != 0 {
		t.Fatalf("refused sign-up wrote %d users: %v", users, err)
	}
	// An unverified account holding a session, e.g. from when mail worked.
	hash, err := hashPassword("a long password")
	if err != nil {
		t.Fatal(err)
	}
	var user uuid.UUID
	if err = db.QueryRow(ctx, `INSERT INTO users(email,name,password_hash) VALUES('legacy@example.test','Legacy',$1) RETURNING id`, hash).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO sessions(token_hash,user_id,expires_at) VALUES($1,$2,now()+interval '1 hour')`, tokenHash("legacy-session"), user); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Resolve(ctx, "legacy-session", uuid.Nil); !errors.Is(err, ErrNoSession) {
		t.Fatalf("unverified session resolved: %v", err)
	}
	if _, session, err := s.SignIn(ctx, "legacy@example.test", "a long password"); !errors.Is(err, ErrAccountMail) || session.Token != "" {
		t.Fatalf("unverified sign-in without mail: %v %q", err, session.Token)
	}
	setupDB := pgtest.IsolatedPool(t)
	pgtest.Store(t, setupDB)
	setup := New(Deps{DB: setupDB, Now: time.Now, SetupToken: "secret"})
	_, session, err := setup.SignUp(ctx, "Owner", "owner@example.test", "a long password", "secret")
	if err != nil || session.Token == "" {
		t.Fatalf("setup sign-up without mail: %v", err)
	}
	if _, err = setup.Resolve(ctx, session.Token, uuid.Nil); err != nil {
		t.Fatalf("setup owner session: %v", err)
	}
}

// A dummy verification must do the same work as a fresh password, without
// hashing a password during service construction.
func TestDummyVerificationCost(t *testing.T) {
	dummy := New(Deps{}).dummyHash
	real, err := hashPassword("test password")
	if err != nil {
		t.Fatal(err)
	}
	for i, field := range strings.Split(real, "$") {
		got := strings.Split(dummy, "$")[i]
		if len(got) != len(field) || i < 4 && got != field {
			t.Fatalf("different PHC parameters at %d", i)
		}
	}
	if ok, err := checkPassword(dummy, "dummy password for timing"); err != nil || ok {
		t.Fatalf("dummy check: %v %v", ok, err)
	}
}
