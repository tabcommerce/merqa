package accounts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var ErrAccountCode = errors.New("this code is incorrect or has expired; request a new one")
var ErrPassword = errors.New("password must contain 10 to 128 characters")
var ErrAccountMail = errors.New("account email is not available; please try again later")
var ErrAccountMailRate = errors.New("please wait before requesting another email")

const (
	// CodeTTL bounds how long an emailed code works.
	CodeTTL = 10 * time.Minute
	// MaxCodeAttempts wrong codes per account and purpose within
	// CodeBudgetWindow spend the budget, across reissued codes: until the
	// window passes even the right code fails and no new code is sent.
	MaxCodeAttempts  = 5
	CodeBudgetWindow = 24 * time.Hour
	// CodesPerDay codes are issued per account and purpose a day, one a minute
	// (account_mail_limits).
	CodesPerDay = 5
	// codeDeliveryTimeout bounds a background code email.
	codeDeliveryTimeout = 30 * time.Second
)

// AccountMailer delivers a 6-digit code for purpose "verify" or "reset".
type AccountMailer interface {
	SendAccountCode(ctx context.Context, to, purpose, code, idempotencyKey string) error
}

// AccountMailEnabled: a mailer is configured and, when it can change at run
// time (the cloud platform email account), it currently has an account.
func (s *Service) AccountMailEnabled() bool {
	if s.deps.HostedMail != nil {
		return s.deps.HostedMail.Enabled()
	}
	return s.deps.Mail != nil
}

// RequestVerification emails a new sign-up code to an unverified account.
// Unknown, verified and throttled addresses and failed deliveries all return
// nil, so the response never reveals an account.
func (s *Service) RequestVerification(ctx context.Context, email string) error {
	return s.requestCode(ctx, email, "verify")
}

// RequestRecovery emails a password reset code, with the same indistinguishable
// response as RequestVerification.
func (s *Service) RequestRecovery(ctx context.Context, email string) error {
	return s.requestCode(ctx, email, "reset")
}

// requestCode answers alike for every address: the code is issued in the
// request (database work only) and emailed in the background, so neither the
// response nor its timing waits on the mail provider for a real account.
func (s *Service) requestCode(ctx context.Context, email, purpose string) error {
	if !s.AccountMailEnabled() {
		return ErrAccountMail
	}
	row, e := sqlc.New(s.deps.DB).GetUserByEmail(ctx, NormalizeEmail(email))
	if errors.Is(e, pgx.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	msg, e := s.issueCode(ctx, row.ID, purpose, nil)
	if errors.Is(e, ErrAccountMailRate) || errors.Is(e, ErrAccountMail) || e == nil && msg.code == "" {
		return nil
	}
	if e != nil {
		return e
	}
	s.pending.Add(1)
	go func() {
		defer s.pending.Done()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), codeDeliveryTimeout)
		defer cancel()
		if e := msg.deliver(ctx, purpose); e != nil {
			s.mailFailure(purpose)
		}
	}()
	return nil
}

func (s *Service) mailFailure(kind string) {
	logger := s.deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.Warn("account email delivery not confirmed", "purpose", kind)
}

// sendCode issues a code and emails it before returning.
func (s *Service) sendCode(ctx context.Context, user uuid.UUID, purpose string, sender AccountMailer) error {
	msg, e := s.issueCode(ctx, user, purpose, sender)
	if e != nil || msg.code == "" {
		return e
	}
	return msg.deliver(ctx, purpose)
}

type issuedCode struct {
	sender   AccountMailer
	to, code string
}

func (msg issuedCode) deliver(ctx context.Context, purpose string) error {
	if e := msg.sender.SendAccountCode(ctx, msg.to, purpose, msg.code, "account-"+purpose+"/"+uuid.NewString()); e != nil {
		return ErrAccountMail
	}
	return nil
}

// issueCode replaces the user's code for purpose and returns it with the
// address to send it to, within the per-account limits (CodesPerDay, one a
// minute; ErrAccountMailRate). Verified accounts get no verify code and a
// spent failure budget gets no code at all: code is "" then.
func (s *Service) issueCode(ctx context.Context, user uuid.UUID, purpose string, prepaid AccountMailer) (issuedCode, error) {
	tx, e := s.deps.DB.Begin(ctx)
	if e != nil {
		return issuedCode{}, e
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	row, e := q.LockUser(ctx, user)
	if e != nil {
		return issuedCode{}, e
	}
	if purpose == "verify" && row.EmailVerifiedAt.Valid {
		return issuedCode{}, nil
	}
	now := s.deps.Now()
	windowStart := timestampValue(now.Add(-CodeBudgetWindow))
	budget, e := q.GetAccountCodeBudget(ctx, sqlc.GetAccountCodeBudgetParams{UserID: user, Purpose: purpose})
	if e == nil && budget.Attempts >= MaxCodeAttempts && budget.CreatedAt.After(windowStart.Time) {
		return issuedCode{}, nil
	}
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return issuedCode{}, e
	}
	if _, e = q.PermitAccountMail(ctx, sqlc.PermitAccountMailParams{UserID: user, Purpose: purpose, NowAt: now, WindowStart: timestampValue(now.Add(-24 * time.Hour)), MinuteAgo: timestampValue(now.Add(-time.Minute))}); errors.Is(e, pgx.ErrNoRows) {
		return issuedCode{}, ErrAccountMailRate
	} else if e != nil {
		return issuedCode{}, e
	}
	sender := prepaid
	if sender == nil {
		sender = s.deps.Mail
		if hosted := s.deps.HostedMail; hosted != nil {
			sender, e = hosted.ReserveCode(ctx, tx, purpose, row.EmailVerifiedAt.Valid)
			if e != nil {
				return issuedCode{}, e
			}
		}
	}
	n, e := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if e != nil {
		return issuedCode{}, e
	}
	code := fmt.Sprintf("%06d", n.Int64())
	if e = q.PutAccountCode(ctx, sqlc.PutAccountCodeParams{UserID: user, Purpose: purpose, CodeHash: codeHash(user, purpose, code), CreatedAt: now, ExpiresAt: now.Add(CodeTTL), WindowStart: windowStart}); e != nil {
		return issuedCode{}, e
	}
	if e = tx.Commit(ctx); e != nil {
		return issuedCode{}, e
	}
	return issuedCode{sender: sender, to: row.Email, code: code}, nil
}

// codeHash binds a code to its user and purpose. ponytail: a 6-digit code
// hashed without a secret is brute-forceable from a database copy; the
// 10-minute lifetime is the bound. Upgrade path: HMAC with a server key.
func codeHash(user uuid.UUID, purpose, code string) []byte {
	sum := sha256.Sum256([]byte(user.String() + "\x00" + purpose + "\x00" + code))
	return sum[:]
}

// VerifyEmail checks a sign-up code, marks the email verified and signs in.
func (s *Service) VerifyEmail(ctx context.Context, email, code string) (User, Session, error) {
	return s.consumeCode(ctx, email, code, "verify", "")
}

// ResetPassword checks a reset code, sets the password, verifies the email,
// clears lockout, revokes every session and signs in with a new one. The new
// password is hashed only once the code is known to be right, outside any
// transaction.
func (s *Service) ResetPassword(ctx context.Context, email, code, password string) (User, Session, error) {
	n := utf8.RuneCountInString(password)
	if n < 10 || n > 128 || len(password) > 512 {
		return User{}, Session{}, ErrPassword
	}
	if !s.AccountMailEnabled() {
		return User{}, Session{}, ErrAccountMail
	}
	if e := s.inCodeTx(ctx, email, code, "reset", func(*sqlc.Queries, sqlc.User) error { return nil }); e != nil {
		return User{}, Session{}, e
	}
	hash, e := s.hash(ctx, password)
	if e != nil {
		return User{}, Session{}, e
	}
	return s.consumeCode(ctx, email, code, "reset", hash)
}

func (s *Service) consumeCode(ctx context.Context, email, code, purpose, hash string) (User, Session, error) {
	if !s.AccountMailEnabled() {
		return User{}, Session{}, ErrAccountMail
	}
	var user User
	var session Session
	e := s.inCodeTx(ctx, email, code, purpose, func(q *sqlc.Queries, row sqlc.User) error {
		now := s.deps.Now()
		if e := q.DeleteAccountCode(ctx, sqlc.DeleteAccountCodeParams{UserID: row.ID, Purpose: purpose}); e != nil {
			return e
		}
		if purpose == "reset" {
			if e := q.ResetAccountPassword(ctx, sqlc.ResetAccountPasswordParams{ID: row.ID, PasswordHash: hash, EmailVerifiedAt: timestampValue(now)}); e != nil {
				return e
			}
			if e := q.DeleteUserSessions(ctx, row.ID); e != nil {
				return e
			}
			if e := q.DeleteAccountCodes(ctx, row.ID); e != nil {
				return e
			}
		} else if e := q.VerifyAccountEmail(ctx, sqlc.VerifyAccountEmailParams{ID: row.ID, EmailVerifiedAt: timestampValue(now)}); e != nil {
			return e
		}
		if e := q.DeleteExpiredSessions(ctx, row.ID); e != nil {
			return e
		}
		var e error
		session, e = s.startSessionWith(ctx, q, row.ID)
		user = toUser(row)
		user.EmailVerified = true
		return e
	})
	if e != nil {
		return User{}, Session{}, e
	}
	return user, session, nil
}

// inCodeTx checks code under the user's row lock and runs use when it is
// right. A wrong code spends one attempt of the failure budget and is
// committed alone; a spent budget, an expired code and an unknown address all
// answer ErrAccountCode.
func (s *Service) inCodeTx(ctx context.Context, email, code, purpose string, use func(*sqlc.Queries, sqlc.User) error) error {
	tx, e := s.deps.DB.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	// The user-row lock serializes this with code issuance, other attempts and sign-in.
	row, e := q.LockUserByEmail(ctx, NormalizeEmail(email))
	if errors.Is(e, pgx.ErrNoRows) {
		return ErrAccountCode
	}
	if e != nil {
		return e
	}
	stored, e := q.GetAccountCode(ctx, sqlc.GetAccountCodeParams{UserID: row.ID, Purpose: purpose, ExpiresAt: s.deps.Now()})
	if errors.Is(e, pgx.ErrNoRows) {
		return ErrAccountCode
	}
	if e != nil {
		return e
	}
	if stored.Attempts >= MaxCodeAttempts {
		return ErrAccountCode
	}
	if subtle.ConstantTimeCompare(stored.CodeHash, codeHash(row.ID, purpose, code)) != 1 {
		if e = q.RecordAccountCodeFailure(ctx, sqlc.RecordAccountCodeFailureParams{UserID: row.ID, Purpose: purpose}); e == nil {
			e = tx.Commit(ctx)
		}
		if e != nil {
			return e
		}
		return ErrAccountCode
	}
	if e = use(q, row); e != nil {
		return e
	}
	return tx.Commit(ctx)
}

func timestampValue(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
