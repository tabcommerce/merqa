package account

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net/mail"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

// CustomerScope comes from the verified connection, not a request or catalog generation.
type CustomerScope struct{ Store, Source uuid.UUID }

type NativeIdentity struct {
	ID                        int64
	Email                     string
	Staff, AllowsRegistration bool
	Profile                   storeapi.Customer
}

// Lookup reads the store's own customers by email (issue/exchange) or by bound ID
// (session validation). A missing identity is ID zero; transport failures are errors.
type Credentials struct {
	DB     *pgxpool.Pool
	Key    []byte
	Now    func() time.Time
	Lookup func(context.Context, CustomerScope, string, int64) (NativeIdentity, error)
	Create func(context.Context, CustomerScope, string) (NativeIdentity, error)
	// Deliver mails a code: scope, the shopper's language, email address and code.
	Deliver func(context.Context, CustomerScope, string, string, string) error
	// Locale is the language this request browses in; the code email is written in it.
	Locale string
	// Native conditional write: refuse a changed old email, staff identity, or occupied target.
	UpdateEmail func(context.Context, CustomerScope, int64, string, string) error
}

var (
	ErrInvalidCode  = errors.New("invalid sign-in code")
	ErrCodeLimit    = errors.New("sign-in rate limit reached")
	ErrInvalidEmail = errors.New("invalid email address")
	errAuthority    = errors.New("customer credentials unavailable")
)

func (c *Credentials) ready(s CustomerScope) bool {
	return s.Store != uuid.Nil && s.Source != uuid.Nil && len(c.Key) >= 32 && c.DB != nil && c.Lookup != nil
}
func (c *Credentials) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Credentials) digest(s CustomerScope, kind string, values ...string) []byte {
	m := hmac.New(sha256.New, c.Key)
	m.Write(s.Store[:])
	m.Write(s.Source[:])
	m.Write([]byte(kind))
	for _, v := range values {
		m.Write([]byte{0})
		m.Write([]byte(v))
	}
	return m.Sum(nil)
}

func emailKey(raw string) string {
	email := strings.ToLower(strings.TrimSpace(raw))
	a, e := mail.ParseAddress(email)
	if e != nil || a.Address != email || len(email) > 254 {
		return ""
	}
	return email
}

func (c *Credentials) admit(ctx context.Context, s CustomerScope, address []byte, ip string, issued bool, now time.Time) error {
	peer, err := netip.ParseAddr(ip)
	if err != nil {
		return errAuthority
	}
	peer = peer.Unmap()
	netKey := peer.String()
	if peer.Is6() {
		netKey = netip.PrefixFrom(peer, 64).Masked().String()
	}
	return pgx.BeginFunc(ctx, c.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if e := q.LockCustomerSignins(ctx); e != nil {
			return e
		}
		n, e := q.AdmitCustomerSignin(ctx, sqlc.AdmitCustomerSigninParams{SourceID: s.Source, AddressHash: address, NetworkHash: c.digest(CustomerScope{Store: s.Store}, "network", netKey), Issued: issued, AttemptedAt: now})
		if e == nil && n == 0 {
			return ErrCodeLimit
		}
		return e
	})
}

func (c *Credentials) Request(ctx context.Context, s CustomerScope, raw, ip string) error {
	if !c.ready(s) || c.Deliver == nil {
		return errAuthority
	}
	email := emailKey(raw)
	if email == "" {
		return ErrInvalidEmail
	}
	address := c.digest(s, "email", email)
	now := c.now()
	if err := c.admit(ctx, s, address, ip, true, now); err != nil {
		return err
	}
	identity, err := c.Lookup(ctx, s, email, 0)
	if err != nil {
		return err
	}
	if identity.Staff || identity.ID == 0 && (!identity.AllowsRegistration || c.Create == nil) || identity.ID != 0 && emailKey(identity.Email) != email {
		return nil
	}
	return c.issue(ctx, s, address, email, identity.ID, now)
}

func (c *Credentials) issue(ctx context.Context, s CustomerScope, subject []byte, email string, customerID int64, now time.Time) error {
	random, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return err
	}
	code := fmt.Sprintf("%06d", random.Int64())
	hash := c.digest(s, "code", string(subject), email, code)
	n, err := sqlc.New(c.DB).SaveCustomerSigninCode(ctx, sqlc.SaveCustomerSigninCodeParams{SourceID: s.Source, AddressHash: subject, CodeHash: hash, CustomerID: customerID, IssuedAt: now})
	if err != nil || n == 0 {
		return err
	}
	// The transport records delivery failure privately. The public response must
	// not reveal whether this address was eligible for mail.
	_ = c.Deliver(ctx, s, c.Locale, email, code)
	return nil
}

func (c *Credentials) consume(ctx context.Context, s CustomerScope, subject []byte, email, code, ip string) (int64, error) {
	now := c.now()
	if err := c.admit(ctx, s, c.digest(s, "email", email), ip, false, now); err != nil {
		return 0, err
	}
	hash := c.digest(s, "code", string(subject), email, code)
	r, err := sqlc.New(c.DB).UseCustomerSigninCode(ctx, sqlc.UseCustomerSigninCodeParams{SourceID: s.Source, AddressHash: subject, CodeHash: hash, Cutoff: now.Add(-10 * time.Minute)})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !hmac.Equal(hash, r.CodeHash) {
		return 0, ErrInvalidCode
	}
	return r.CustomerID, err
}

func (c *Credentials) Exchange(ctx context.Context, s CustomerScope, raw, code, ip string) (string, error) {
	if !c.ready(s) {
		return "", errAuthority
	}
	email := emailKey(raw)
	if email == "" {
		return "", ErrInvalidCode
	}
	address := c.digest(s, "email", email)
	customerID, err := c.consume(ctx, s, address, email, code, ip)
	if err != nil {
		return "", err
	}
	identity, err := c.Lookup(ctx, s, email, 0)
	if err != nil {
		return "", err
	}
	if identity.Staff || customerID != identity.ID {
		return "", ErrInvalidCode
	}
	if identity.ID == 0 {
		if !identity.AllowsRegistration || c.Create == nil {
			return "", ErrInvalidCode
		}
		identity, err = c.Create(ctx, s, email)
		if err != nil {
			return "", err
		}
	}
	if identity.ID <= 0 || identity.Staff || emailKey(identity.Email) != email {
		return "", ErrInvalidCode
	}
	return c.openSession(ctx, s, identity.ID, address, platformSessionPrefix, c.now().Add(14*24*time.Hour))
}

func (c *Credentials) openSession(ctx context.Context, s CustomerScope, id int64, address []byte, prefix string, expires time.Time) (string, error) {
	var secret [32]byte
	rand.Read(secret[:])
	token := prefix + base64.RawURLEncoding.EncodeToString(secret[:])
	err := pgx.BeginFunc(ctx, c.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if e := q.BindCustomerAccount(ctx, sqlc.BindCustomerAccountParams{SourceID: s.Source, CustomerID: id}); e != nil {
			return e
		}
		return q.CreateCustomerAccountSession(ctx, sqlc.CreateCustomerAccountSessionParams{SourceID: s.Source, CustomerID: id, SessionHash: c.digest(s, "session", token), AddressHash: address, ExpiresAt: expires})
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// A PG credential must never be interpreted as a WordPress cookie. Even
// after cohort removal, legacy integrations cannot forward its secret.
const platformSessionPrefix = "pg1."

func PlatformSession(token string) bool { return strings.HasPrefix(token, platformSessionPrefix) }

func (c *Credentials) Resolve(ctx context.Context, s CustomerScope, token string) (NativeIdentity, error) {
	if !c.ready(s) {
		return NativeIdentity{}, errAuthority
	}
	q := sqlc.New(c.DB)
	r, err := q.ReadCustomerAccountSession(ctx, sqlc.ReadCustomerAccountSessionParams{SourceID: s.Source, SessionHash: c.digest(s, "session", token), At: c.now()})
	if errors.Is(err, pgx.ErrNoRows) {
		return NativeIdentity{}, ErrSignedOut
	}
	if err != nil {
		return NativeIdentity{}, err
	}
	if strings.HasPrefix(token, samplePrefix) {
		if err := c.sampleEnabled(ctx); err != nil {
			return NativeIdentity{}, err
		}
	}
	identity, err := c.Lookup(ctx, s, "", r.CustomerID)
	if err != nil {
		return NativeIdentity{}, err
	}
	if identity.ID != r.CustomerID || identity.Staff || !hmac.Equal(r.AddressHash, c.digest(s, "email", emailKey(identity.Email))) {
		err = q.RevokeCustomerAccountSessions(ctx, sqlc.RevokeCustomerAccountSessionsParams{SourceID: s.Source, CustomerID: r.CustomerID})
		if err != nil {
			return NativeIdentity{}, err
		}
		return NativeIdentity{}, ErrSignedOut
	}
	return identity, nil
}

func (c *Credentials) Logout(ctx context.Context, s CustomerScope, token string) error {
	if !c.ready(s) {
		return errAuthority
	}
	_, err := sqlc.New(c.DB).EndCustomerAccountSession(ctx, sqlc.EndCustomerAccountSessionParams{SourceID: s.Source, SessionHash: c.digest(s, "session", token)})
	return err
}
