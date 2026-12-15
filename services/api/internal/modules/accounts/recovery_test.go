package accounts

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

type sentCode struct{ to, purpose, code, key string }
type codeMailer struct {
	mu   sync.Mutex
	sent []sentCode
	fail bool
}

func (m *codeMailer) SendAccountCode(_ context.Context, to, purpose, code, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, sentCode{to, purpose, code, key})
	if m.fail {
		return errors.New("delivery failed")
	}
	return nil
}

var sixDigits = regexp.MustCompile(`^[0-9]{6}$`)

func (m *codeMailer) last(t *testing.T, purpose string) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sent) == 0 {
		t.Fatal("no code sent")
	}
	c := m.sent[len(m.sent)-1]
	if c.purpose != purpose || !sixDigits.MatchString(c.code) {
		t.Fatalf("unexpected code mail %+v", c)
	}
	return c.code
}

func (m *codeMailer) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sent)
}

// wrong returns a valid-looking code different from code.
func wrong(code string) string {
	if code == "000000" {
		return "111111"
	}
	return "000000"
}

func TestAccountCodeLimits(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	ctx := context.Background()
	now := time.Now().UTC()
	mail := &codeMailer{}
	s := New(Deps{OpenRegistration: true, DB: db, Now: func() time.Time { return now }, Mail: mail})

	user, session, err := s.SignUp(ctx, "Owner", "Owner@Example.test", "secure password")
	if err != nil || session.Token != "" || user.EmailVerified {
		t.Fatal("sign-up must wait for the code", err, session.Token)
	}
	code := mail.last(t, "verify")
	var stored []byte
	if err = db.QueryRow(ctx, `SELECT code_hash FROM account_codes WHERE user_id=$1`, user.ID).Scan(&stored); err != nil || strings.Contains(string(stored), code) {
		t.Fatal("code must be stored only as a hash", err)
	}
	// Unknown and already-handled addresses look the same as real ones.
	if _, _, err = s.VerifyEmail(ctx, "nobody@example.test", code); !errors.Is(err, ErrAccountCode) {
		t.Fatal("unknown email", err)
	}
	err = s.RequestVerification(ctx, "nobody@example.test")
	s.pending.Wait()
	if err != nil {
		t.Fatal("unknown email resend reveals account", err)
	}
	// One minute between sends; the earlier code stays valid meanwhile.
	sent := mail.count()
	err = s.RequestVerification(ctx, "owner@example.test")
	s.pending.Wait()
	if err != nil || mail.count() != sent {
		t.Fatal("resend inside a minute", err)
	}
	// Five wrong codes invalidate it, even the right one afterwards.
	for i := 0; i < 5; i++ {
		if _, _, err = s.VerifyEmail(ctx, "owner@example.test", wrong(code)); !errors.Is(err, ErrAccountCode) {
			t.Fatal("wrong code", i, err)
		}
	}
	if _, _, err = s.VerifyEmail(ctx, "owner@example.test", code); !errors.Is(err, ErrAccountCode) {
		t.Fatal("code survived five failures", err)
	}
	// They also spent the account's verify budget for the day.
	now = now.Add(CodeBudgetWindow)
	// A failed delivery grants nothing and can be retried after the limit.
	mail.fail = true
	now = now.Add(61 * time.Second)
	err = s.RequestVerification(ctx, "owner@example.test")
	s.pending.Wait()
	if err != nil {
		t.Fatal("delivery failure reveals account", err)
	}
	mail.fail = false
	now = now.Add(61 * time.Second)
	err = s.RequestVerification(ctx, "owner@example.test")
	s.pending.Wait()
	if err != nil {
		t.Fatal(err)
	}
	code = mail.last(t, "verify")
	// Codes expire after ten minutes.
	now = now.Add(11 * time.Minute)
	if _, _, err = s.VerifyEmail(ctx, "owner@example.test", code); !errors.Is(err, ErrAccountCode) {
		t.Fatal("expired code", err)
	}
	now = now.Add(time.Minute)
	err = s.RequestVerification(ctx, "owner@example.test")
	s.pending.Wait()
	if err != nil {
		t.Fatal(err)
	}
	code = mail.last(t, "verify")
	// A reset code does not verify sign-up and vice versa.
	verified, session, err := s.VerifyEmail(ctx, " OWNER@example.test ", code)
	if err != nil || session.Token == "" || !verified.EmailVerified {
		t.Fatal("verification must sign in", err)
	}
	if _, err = s.Resolve(ctx, session.Token, uuid.Nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.VerifyEmail(ctx, "owner@example.test", code); !errors.Is(err, ErrAccountCode) {
		t.Fatal("replayed code", err)
	}
	// Verified accounts sign in with the password alone and get no more codes.
	sent = mail.count()
	if _, session, err = s.SignIn(ctx, "owner@example.test", "secure password"); err != nil || session.Token == "" || mail.count() != sent {
		t.Fatal("verified sign-in", err)
	}
	now = now.Add(2 * time.Minute)
	err = s.RequestVerification(ctx, "owner@example.test")
	s.pending.Wait()
	if err != nil || mail.count() != sent {
		t.Fatal("verified account received a code", err)
	}
}

func TestPasswordResetByCode(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	ctx := context.Background()
	now := time.Now().UTC()
	mail := &codeMailer{}
	s := New(Deps{OpenRegistration: true, DB: db, Now: func() time.Time { return now }, Mail: mail})
	if _, _, err := s.SignUp(ctx, "Owner", "owner@example.test", "old secure password"); err != nil {
		t.Fatal(err)
	}
	if _, session, err := s.VerifyEmail(ctx, "owner@example.test", mail.last(t, "verify")); err != nil || session.Token == "" {
		t.Fatal(err)
	}
	_, old, err := s.SignIn(ctx, "owner@example.test", "old secure password")
	if err != nil {
		t.Fatal(err)
	}
	err = s.RequestRecovery(ctx, "OWNER@example.test")
	s.pending.Wait()
	if err != nil {
		t.Fatal(err)
	}
	code := mail.last(t, "reset")
	sent := mail.count()
	err = s.RequestRecovery(ctx, "nobody@example.test")
	s.pending.Wait()
	if err != nil || mail.count() != sent {
		t.Fatal("unknown account exposed", err)
	}
	err = s.RequestRecovery(ctx, "owner@example.test")
	s.pending.Wait()
	if err != nil || mail.count() != sent {
		t.Fatal("email flood", err)
	}
	if _, _, err = s.ResetPassword(ctx, "owner@example.test", code, "short"); !errors.Is(err, ErrPassword) {
		t.Fatal("short password", err)
	}
	if _, _, err = s.VerifyEmail(ctx, "owner@example.test", code); !errors.Is(err, ErrAccountCode) {
		t.Fatal("reset code verified email", err)
	}
	if _, _, err = s.ResetPassword(ctx, "owner@example.test", wrong(code), "new secure password"); !errors.Is(err, ErrAccountCode) {
		t.Fatal("wrong reset code", err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	sessions := make(chan Session, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, s, err := s.ResetPassword(ctx, "owner@example.test", code, "new secure password")
			results <- err
			sessions <- s
		}()
	}
	wg.Wait()
	close(results)
	close(sessions)
	success := 0
	for err := range results {
		if err == nil {
			success++
		} else if !errors.Is(err, ErrAccountCode) {
			t.Fatal(err)
		}
	}
	if success != 1 {
		t.Fatal("single use", success)
	}
	var fresh Session
	for s := range sessions {
		if s.Token != "" {
			fresh = s
		}
	}
	if _, err = s.Resolve(ctx, old.Token, uuid.Nil); !errors.Is(err, ErrNoSession) {
		t.Fatal("old session survived", err)
	}
	if _, err = s.Resolve(ctx, fresh.Token, uuid.Nil); err != nil {
		t.Fatal("reset must sign in", err)
	}
	if _, _, err = s.SignIn(ctx, "owner@example.test", "old secure password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal("old password works", err)
	}
	if _, _, err = s.SignIn(ctx, "owner@example.test", "new secure password"); err != nil {
		t.Fatal(err)
	}
	mail.fail = true
	now = now.Add(2 * time.Minute)
	err = s.RequestRecovery(ctx, "owner@example.test")
	s.pending.Wait()
	if err != nil {
		t.Fatal("delivery failure reveals account", err)
	}
}

// A reset proves the inbox, so it also verifies an account that never
// received or used its sign-up code (including one someone else registered).
func TestPasswordResetVerifiesEmail(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	ctx := context.Background()
	mail := &codeMailer{}
	s := New(Deps{OpenRegistration: true, DB: db, Now: time.Now, Mail: mail})
	if _, _, err := s.SignUp(ctx, "Squatter", "owner@example.test", "squatter password"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SignUp(ctx, "Owner", "owner@example.test", "owner password"); !errors.Is(err, ErrEmailTaken) {
		t.Fatal("duplicate", err)
	}
	if err := s.RequestRecovery(ctx, "owner@example.test"); err != nil {
		t.Fatal(err)
	}
	s.pending.Wait()
	user, session, err := s.ResetPassword(ctx, "owner@example.test", mail.last(t, "reset"), "owner password")
	if err != nil || !user.EmailVerified || session.Token == "" {
		t.Fatal("reset must verify and sign in", err)
	}
	if _, _, err = s.SignIn(ctx, "owner@example.test", "squatter password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal("squatter password survived", err)
	}
}

// Wrong reset codes spend one failure budget per account and purpose, and a
// reissued code inherits what is left of it. Once it is spent even the right
// code fails and no new code is sent until the window passes. A wrong code
// never runs argon2, and issuing is capped per day.
func TestResetCodesShareOneFailureBudget(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	ctx := context.Background()
	now := time.Now().UTC()
	mail := &codeMailer{}
	s := New(Deps{OpenRegistration: true, DB: db, Now: func() time.Time { return now }, Mail: mail})
	user, _, err := s.SignUp(ctx, "Owner", "owner@example.test", "old secure password")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.VerifyEmail(ctx, "owner@example.test", mail.last(t, "verify")); err != nil {
		t.Fatal(err)
	}
	var hashes atomic.Int32
	s.hasher = func(password string) (string, error) { hashes.Add(1); return hashPassword(password) }
	request := func() {
		t.Helper()
		now = now.Add(61 * time.Second)
		if err := s.RequestRecovery(ctx, "owner@example.test"); err != nil {
			t.Fatal(err)
		}
		s.pending.Wait()
	}
	guess := func(code string, times int) {
		t.Helper()
		for i := range times {
			if _, _, err := s.ResetPassword(ctx, "owner@example.test", code, "new secure password"); !errors.Is(err, ErrAccountCode) {
				t.Fatalf("guess %d: %v", i+1, err)
			}
		}
	}
	request()
	code := mail.last(t, "reset")
	guess(wrong(code), MaxCodeAttempts-2)
	request()
	code = mail.last(t, "reset")
	guess(wrong(code), 2)
	if hashes.Load() != 0 {
		t.Fatalf("wrong codes ran argon2 %d times", hashes.Load())
	}
	guess(code, 1)
	sent := mail.count()
	request()
	if mail.count() != sent {
		t.Fatal("a spent budget still received a code")
	}
	now = now.Add(CodeBudgetWindow)
	request()
	if _, session, err := s.ResetPassword(ctx, "owner@example.test", mail.last(t, "reset"), "new secure password"); err != nil || session.Token == "" {
		t.Fatalf("the budget must come back after its window: %v", err)
	}
	if hashes.Load() != 1 {
		t.Fatalf("argon2 ran %d times for one reset", hashes.Load())
	}
	// Five codes a day per account and purpose; past that the answer stays
	// the same but nothing new is stored or sent.
	for range CodesPerDay - 1 {
		request()
	}
	var stored []byte
	if err = db.QueryRow(ctx, `SELECT code_hash FROM account_codes WHERE user_id=$1 AND purpose='reset'`, user.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	sent = mail.count()
	request()
	var after []byte
	if err = db.QueryRow(ctx, `SELECT code_hash FROM account_codes WHERE user_id=$1 AND purpose='reset'`, user.ID).Scan(&after); err != nil || mail.count() != sent || string(after) != string(stored) {
		t.Fatalf("the daily cap issued a code: sent %d→%d, replaced %v (%v)", sent, mail.count(), string(after) != string(stored), err)
	}
}
