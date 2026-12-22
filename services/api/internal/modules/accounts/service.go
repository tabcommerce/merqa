// Package accounts owns merchant sign-up, sign-in and sessions. A session
// identifies a user; which store a request acts in is decided per request
// from the user's memberships (Resolve), so one account can work in several
// stores at once, one per browser tab.
package accounts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

const (
	// SessionTTL is absolute; signing in again starts a new session.
	// ponytail: no sliding renewal or "sign out everywhere" yet.
	SessionTTL = 30 * 24 * time.Hour
	// FreeSignInFailures consecutive wrong passwords cost nothing; each one
	// after that locks the account for SignInDelay, doubling up to
	// MaxSignInDelay. A success or a password reset starts over.
	FreeSignInFailures = 5
	MaxSignInDelay     = 15 * time.Minute
)

// SignInDelay is how long the account waits after its failures-th
// consecutive failure (zero within the free ones).
func SignInDelay(failures int) time.Duration {
	if failures < FreeSignInFailures {
		return 0
	}
	delay := 30 * time.Second
	for range min(failures-FreeSignInFailures, 10) {
		delay *= 2
	}
	return min(delay, MaxSignInDelay)
}

var (
	ErrSetupTokenUnconfigured = errors.New("configure ADMIN_SETUP_TOKEN before creating the owner account")
	ErrSetupTokenInvalid      = errors.New("the setup token is missing or incorrect")
	ErrRegistrationClosed     = errors.New("registration is closed on this instance")
	ErrEmailTaken             = errors.New("an account with this email already exists")
	ErrInvalidCredentials     = errors.New("email or password is incorrect")
	ErrNoSession              = errors.New("not signed in")
)

type MemberResolver func(context.Context, uuid.UUID, uuid.UUID) (Access, error)

type Deps struct {
	Mail             AccountMailer
	HostedMail       HostedAccountMail
	Logger           *slog.Logger
	ResolveMember    MemberResolver
	OpenRegistration bool
	// Invited reports whether a token is a pending team invitation for an
	// email: the one way a second account joins a closed instance.
	Invited    func(ctx context.Context, email, token string) (bool, error)
	MultiStore bool
	SetupToken string
	// AdminOrigin is this store's Admin origin (ADMIN_ORIGIN): the audience a Merqa Host ticket
	// must name. Empty turns Host sign-in off.
	AdminOrigin string
	DB          *pgxpool.Pool
	Now         func() time.Time
}

type Service struct {
	support supportSessions
	deps    Deps
	// hasher is hashPassword; tests count its calls.
	hasher func(string) (string, error)
	// dummyHash keeps sign-in for unknown emails as slow as for real ones.
	dummyHash string
	// pending counts code emails still being delivered in the background.
	pending sync.WaitGroup
}

func New(deps Deps) *Service {
	// The dummy is never a credential. Only its PHC parameters and field
	// lengths matter: verification still runs one full Argon2 under hashSlots.
	dummy := encodeHash(make([]byte, 16), make([]byte, argonKeyLen))
	return &Service{deps: deps, dummyHash: dummy, hasher: hashPassword}
}

type User struct {
	EmailVerified bool
	ID            uuid.UUID
	Email         string
	Name          string
	// Locale is the Admin interface language the member chose; empty follows the browser.
	Locale string
}

// Session is the cookie value handed to the browser once; only its hash is
// stored.
type Session struct {
	Token     string
	ExpiresAt time.Time
}

// Access is what a request may do: the signed-in user and, when it named a
// store the user belongs to, that store and role.
type Access struct {
	SupportPreviews *SupportPreviews
	SupportScope    string
	SupportName     string
	UserID          uuid.UUID
	StoreID         uuid.UUID // uuid.Nil without a membership in the requested store
	Role            string
	Locale          string // Saved Admin language, empty follows the browser.
	// RoleName is the display name of a store-defined role (paid team roles); empty otherwise.
	RoleName    string
	Permissions []string
}

// Can reports whether the access holds permission; owners hold every one.
func (a Access) Can(permission string) bool {
	return a.Role == "owner" || slices.Contains(a.Permissions, permission)
}

func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// SignUp creates an account. With account mail configured the email must be
// verified first: no session is started (Session.Token is empty) and a code is
// emailed for VerifyEmail. Otherwise the new (setup) owner is signed in. Open
// registration always needs the code, so without account mail it refuses
// with ErrAccountMail.
func (s *Service) SignUp(ctx context.Context, name, email, password string, setupToken ...string) (User, Session, error) {
	if s.deps.OpenRegistration {
		return s.openSignUp(ctx, name, email, password)
	}
	user, session, err := s.setupSignUp(ctx, name, email, password, setupToken...)
	if err == nil && s.AccountMailEnabled() {
		s.challenge(ctx, user.ID, nil)
	}
	return user, session, err
}

// SignUpInvited creates the account a pending team invitation was sent to.
// Registration stays closed to everyone else, and a wrong token answers the
// same refusal an uninvited visitor gets. The new account accepts the
// invitation afterwards, as an existing one does.
func (s *Service) SignUpInvited(ctx context.Context, name, email, password, invitation string) (User, Session, error) {
	if s.deps.Invited == nil {
		return User{}, Session{}, ErrRegistrationClosed
	}
	if ok, err := s.deps.Invited(ctx, NormalizeEmail(email), invitation); err != nil {
		return User{}, Session{}, err
	} else if !ok {
		return User{}, Session{}, ErrRegistrationClosed
	}
	hash, err := s.hash(ctx, password)
	if err != nil {
		return User{}, Session{}, err
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return User{}, Session{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	user, err := createUser(ctx, q, name, email, hash)
	var session Session
	if err == nil && !s.AccountMailEnabled() {
		session, err = s.startSessionWith(ctx, q, user.ID)
	}
	if err != nil {
		return User{}, Session{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return User{}, Session{}, err
	}
	if s.AccountMailEnabled() {
		s.challenge(ctx, user.ID, nil)
	}
	return user, session, nil
}

// challenge emails a verify code. A failed or throttled send is recoverable
// through RequestVerification, so it never fails the caller.
func (s *Service) challenge(ctx context.Context, user uuid.UUID, sender AccountMailer) {
	if e := s.sendCode(ctx, user, "verify", sender); e != nil && !errors.Is(e, ErrAccountMailRate) {
		s.mailFailure("verify")
	}
}

// requireVerified: sessions count only for verified users. Open registration
// always requires it, whether or not account mail works at the moment; a
// setup-token instance requires it once account mail is configured.
func (s *Service) requireVerified() bool {
	return s.deps.OpenRegistration || s.AccountMailEnabled()
}

// HostedAccountMail reserves codes against the locked account state and bounds
// registration attempts before hashing. Self-hosted setup uses its local sender.
type HostedAccountMail interface {
	Enabled() bool
	AdmitAddress(context.Context, string) error
	ReserveCode(ctx context.Context, tx pgx.Tx, purpose string, verified bool) (AccountMailer, error)
}

func (s *Service) AdmitSignupAddress(ctx context.Context, address string) error {
	if hosted := s.deps.HostedMail; s.deps.OpenRegistration && hosted != nil {
		return hosted.AdmitAddress(ctx, address)
	}
	return nil
}

func (s *Service) openSignUp(ctx context.Context, name, email, password string) (User, Session, error) {
	if !s.AccountMailEnabled() {
		return User{}, Session{}, ErrAccountMail
	}
	hash, err := s.hash(ctx, password)
	if err != nil {
		return User{}, Session{}, err
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return User{}, Session{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	user, err := createUser(ctx, sqlc.New(tx), name, email, hash)
	if err != nil {
		return User{}, Session{}, err
	}
	var sender AccountMailer
	if platform := s.deps.HostedMail; platform != nil {
		sender, err = platform.ReserveCode(ctx, tx, "signup", false)
		if err != nil {
			return User{}, Session{}, ErrAccountMail
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return User{}, Session{}, err
	}
	s.challenge(ctx, user.ID, sender)
	return user, Session{}, nil
}

func (s *Service) setupSignUp(ctx context.Context, name, email, password string, setupToken ...string) (User, Session, error) {
	// Refuse a closed instance before paying for the hash; the transaction checks again.
	if n, err := sqlc.New(s.deps.DB).CountUsers(ctx); err != nil {
		return User{}, Session{}, err
	} else if n > 0 {
		return User{}, Session{}, ErrRegistrationClosed
	}
	hash, err := s.hash(ctx, password)
	if err != nil {
		return User{}, Session{}, err
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return User{}, Session{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if err = q.LockAccountSetup(ctx); err != nil {
		return User{}, Session{}, err
	}
	n, err := q.CountUsers(ctx)
	if err != nil {
		return User{}, Session{}, err
	}
	if n > 0 {
		return User{}, Session{}, ErrRegistrationClosed
	}
	if s.deps.SetupToken == "" {
		return User{}, Session{}, ErrSetupTokenUnconfigured
	}
	provided := ""
	if len(setupToken) > 0 {
		provided = setupToken[0]
	}
	a, b := sha256.Sum256([]byte(provided)), sha256.Sum256([]byte(s.deps.SetupToken))
	if subtle.ConstantTimeCompare(a[:], b[:]) != 1 {
		return User{}, Session{}, ErrSetupTokenInvalid
	}
	user, err := createUser(ctx, q, name, email, hash)
	var session Session
	if err == nil && !s.AccountMailEnabled() {
		session, err = s.startSessionWith(ctx, q, user.ID)
	}
	if err != nil {
		return User{}, Session{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return User{}, Session{}, err
	}
	return user, session, nil
}

// Instance reports installation state without exposing the setup token.
type Instance struct {
	AccountEmailEnabled bool
	Registration        string
	MultiStore          bool
}

func (s *Service) Instance(ctx context.Context) (Instance, error) {
	out := Instance{Registration: "open", MultiStore: s.deps.MultiStore, AccountEmailEnabled: s.AccountMailEnabled()}
	if s.deps.OpenRegistration {
		return out, nil
	}
	count, err := sqlc.New(s.deps.DB).CountUsers(ctx)
	if err != nil {
		return Instance{}, err
	}
	out.Registration = "setup"
	if count > 0 {
		out.Registration = "closed"
	}
	return out, nil
}
func createUser(ctx context.Context, q *sqlc.Queries, name, email, hash string) (User, error) {
	row, err := q.CreateUser(ctx, sqlc.CreateUserParams{
		Email: NormalizeEmail(email), Name: strings.TrimSpace(name), PasswordHash: hash,
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return User{}, ErrEmailTaken
	}
	if err != nil {
		return User{}, err
	}
	return toUser(row), nil
}

// SignIn checks the password. An unverified account (with account mail
// configured) gets a new code instead of a session: Session.Token is empty.
// A wrong password, an unknown email and an account waiting out its
// SignInDelay all answer ErrInvalidCredentials after the same argon2 work.
func (s *Service) SignIn(ctx context.Context, email, password string) (User, Session, error) {
	return s.authenticate(ctx, email, password, uuid.Nil)
}

// ConfirmPassword verifies this operation only. It never mints a session,
// changes the browser's credentials, or leaves a reusable elevated window.
func (s *Service) ConfirmPassword(ctx context.Context, token, password string) error {
	access, err := s.Resolve(ctx, token, uuid.Nil)
	if err != nil || access.SupportScope != "" || access.UserID == uuid.Nil {
		return ErrInvalidCredentials
	}
	user, err := sqlc.New(s.deps.DB).GetUser(ctx, access.UserID)
	if err != nil {
		return ErrInvalidCredentials
	}
	_, _, err = s.authenticate(ctx, user.Email, password, access.UserID)
	return err
}
func (s *Service) authenticate(ctx context.Context, email, password string, confirm uuid.UUID) (User, Session, error) {
	found, err := sqlc.New(s.deps.DB).GetUserByEmail(ctx, NormalizeEmail(email))
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err = s.verify(ctx, s.dummyHash, password); err != nil {
			return User{}, Session{}, err
		}
		return User{}, Session{}, ErrInvalidCredentials
	}
	if err != nil {
		return User{}, Session{}, err
	}
	// The hash runs before the row lock, so a flood cannot hold locks or
	// pooled connections while argon2 works. An account Merqa Host created has no password
	// until its owner sets one: it does the same work and no password matches.
	hash := found.PasswordHash
	if hash == "" {
		hash = s.dummyHash
	}
	ok, err := s.verify(ctx, hash, password)
	if err != nil {
		return User{}, Session{}, err
	}
	ok = ok && found.PasswordHash != ""
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return User{}, Session{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	row, err := q.LockUser(ctx, found.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, Session{}, ErrInvalidCredentials
	}
	if err != nil {
		return User{}, Session{}, err
	}
	now := s.deps.Now()
	// Attempts while the account waits do not count, so they cannot extend the wait.
	// A password changed since the check above makes this attempt void.
	if row.LockedUntil.Valid && row.LockedUntil.Time.After(now) || row.PasswordHash != found.PasswordHash {
		return User{}, Session{}, ErrInvalidCredentials
	}
	if !ok {
		failures := min(int(row.FailedSignIns)+1, 1000)
		lock := pgtype.Timestamptz{}
		if delay := SignInDelay(failures); delay > 0 {
			lock = pgtype.Timestamptz{Time: now.Add(delay), Valid: true}
		}
		if err := q.RecordFailedSignIn(ctx, sqlc.RecordFailedSignInParams{ID: row.ID, Failures: int32(failures), LockedUntil: lock}); err != nil {
			return User{}, Session{}, err
		}
		if err = tx.Commit(ctx); err != nil {
			return User{}, Session{}, err
		}
		return User{}, Session{}, ErrInvalidCredentials
	}
	if confirm != uuid.Nil && (row.ID != confirm || !row.EmailVerifiedAt.Valid && s.requireVerified()) {
		return User{}, Session{}, ErrInvalidCredentials
	}
	if err := q.RecordSignIn(ctx, row.ID); err != nil {
		return User{}, Session{}, err
	}
	if confirm != uuid.Nil {
		return toUser(row), Session{}, tx.Commit(ctx)
	}
	if !row.EmailVerifiedAt.Valid && s.requireVerified() {
		if err = tx.Commit(ctx); err != nil {
			return User{}, Session{}, err
		}
		if !s.AccountMailEnabled() {
			return User{}, Session{}, ErrAccountMail
		}
		s.challenge(ctx, row.ID, nil)
		return toUser(row), Session{}, nil
	}
	if err := q.DeleteExpiredSessions(ctx, row.ID); err != nil {
		return User{}, Session{}, err
	}
	session, err := s.startSessionWith(ctx, q, row.ID)
	if err != nil {
		return User{}, Session{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return User{}, Session{}, err
	}
	return toUser(row), session, nil
}

func (s *Service) SignOut(ctx context.Context, token string) error {
	if strings.HasPrefix(token, supportPrefix) {
		return s.endSupport(ctx, token)
	}
	return sqlc.New(s.deps.DB).DeleteSession(ctx, tokenHash(token))
}

// Resolve checks a session token and the user's membership in storeID
// (uuid.Nil when the request names no store).
func (s *Service) Resolve(ctx context.Context, token string, storeID uuid.UUID) (Access, error) {
	if token == "" {
		return Access{}, ErrNoSession
	}
	row, err := sqlc.New(s.deps.DB).ResolveSession(ctx, sqlc.ResolveSessionParams{TokenHash: tokenHash(token), RequireVerified: s.requireVerified()})
	if errors.Is(err, pgx.ErrNoRows) {
		return Access{}, ErrNoSession
	}
	if err != nil {
		return Access{}, err
	}
	if storeID != uuid.Nil && storeID != row.StoreID {
		return Access{UserID: row.UserID}, nil
	}
	storeID = row.StoreID
	access := Access{UserID: row.UserID, Locale: row.Locale.String}
	if row.StoreRole.Valid {
		access.StoreID, access.Role = storeID, row.StoreRole.String
	} else if storeID != uuid.Nil && s.deps.ResolveMember != nil {
		member, err := s.deps.ResolveMember(ctx, row.UserID, storeID)
		member.Locale = access.Locale
		return member, err
	}
	return access, nil
}

func (s *Service) User(ctx context.Context, id uuid.UUID) (User, error) {
	row, err := sqlc.New(s.deps.DB).GetUser(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNoSession
	}
	return toUser(row), err
}

func (s *Service) startSession(ctx context.Context, userID uuid.UUID) (Session, error) {
	return s.startSessionWith(ctx, sqlc.New(s.deps.DB), userID)
}
func (s *Service) startSessionWith(ctx context.Context, q *sqlc.Queries, userID uuid.UUID) (Session, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return Session{}, err
	}
	session := Session{Token: base64.RawURLEncoding.EncodeToString(raw), ExpiresAt: s.deps.Now().Add(SessionTTL)}
	err := q.CreateSession(ctx, sqlc.CreateSessionParams{
		TokenHash: tokenHash(session.Token), UserID: userID, ExpiresAt: session.ExpiresAt,
	})
	return session, err
}

func tokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func toUser(row sqlc.User) User {
	return User{ID: row.ID, Email: row.Email, Name: row.Name, EmailVerified: row.EmailVerifiedAt.Valid, Locale: row.Locale.String}
}

// Locales are the Admin interface languages a member can choose (packages/web/i18n LOCALES).
var Locales = []string{"en", "es", "fr", "de", "zh-CN"}

// ErrUnsupportedLocale: the language is not one of Locales.
var ErrUnsupportedLocale = errors.New("unsupported interface language")

// SetLocale saves the member's interface language; an empty locale follows the browser.
func (s *Service) SetLocale(ctx context.Context, id uuid.UUID, locale string) (User, error) {
	if locale != "" && !slices.Contains(Locales, locale) {
		return User{}, ErrUnsupportedLocale
	}
	row, err := sqlc.New(s.deps.DB).SetUserLocale(ctx, sqlc.SetUserLocaleParams{ID: id, Locale: pgtype.Text{String: locale, Valid: locale != ""}})
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNoSession
	}
	return toUser(row), err
}
