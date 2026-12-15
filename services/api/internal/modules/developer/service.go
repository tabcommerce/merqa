// Package developer owns bounded device grants, separate from browser sessions.
package developer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var (
	ErrInvalid      = errors.New("invalid device authorization request")
	ErrPending      = errors.New("authorization is pending")
	ErrSlowDown     = errors.New("poll less frequently")
	ErrClosed       = errors.New("authorization is denied, expired or already used")
	ErrUnauthorized = errors.New("device authorization is invalid; sign in again")
)
var scopes = []string{"theme.read", "theme.write", "theme.preview", "theme.publish"}

// MaxPendingAttempts caps unexpired device authorizations across all sources.
// It is the backstop; the HTTP route also limits starts per client address.
const MaxPendingAttempts = 20000

type MemberResolver func(context.Context, sqlc.DBTX, uuid.UUID, uuid.UUID) (accounts.Access, error)

type Deps struct {
	DB            *pgxpool.Pool
	Now           func() time.Time
	ResolveMember MemberResolver
}
type Service struct{ deps Deps }

func New(d Deps) *Service { return &Service{deps: d} }

type Attempt struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
	ExpiresIn  int    `json:"expires_in"`
	Interval   int    `json:"interval"`
}
type Tokens struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresIn    int       `json:"expires_in"`
	DeviceID     uuid.UUID `json:"device_id"`
	StoreID      uuid.UUID `json:"store_id"`
	Scopes       []string  `json:"scopes"`
}
type Identity struct {
	DeviceID uuid.UUID `json:"device_id"`
	UserID   uuid.UUID `json:"user_id"`
	StoreID  uuid.UUID `json:"store_id"`
	Scopes   []string  `json:"scopes"`
}
type Device struct {
	ID         uuid.UUID `json:"id"`
	StoreID    uuid.UUID `json:"store_id"`
	Name       string    `json:"name"`
	Scopes     []string  `json:"scopes"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	Revoked    bool      `json:"revoked"`
}

func hash(raw string) []byte { sum := sha256.Sum256([]byte(raw)); return sum[:] }
func secret() (string, error) {
	b := make([]byte, 32)
	_, err := rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b), err
}
func codeHash(code string) []byte {
	return hash(strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", "")))
}
func (s *Service) Start(ctx context.Context, name string, requested []string) (Attempt, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 || strings.ContainsFunc(name, unicode.IsControl) || !slices.Contains(requested, "theme.read") || len(requested) > len(scopes) {
		return Attempt{}, ErrInvalid
	}
	requested = slices.Clone(requested)
	slices.Sort(requested)
	for i, scope := range requested {
		if !slices.Contains(scopes, scope) || (i > 0 && requested[i-1] == scope) {
			return Attempt{}, ErrInvalid
		}
	}
	device, err := secret()
	if err != nil {
		return Attempt{}, err
	}
	code := make([]byte, 8)
	if _, err = rand.Read(code); err != nil {
		return Attempt{}, err
	}
	raw := strings.ToUpper(hex.EncodeToString(code))
	display := raw[:4] + "-" + raw[4:8] + "-" + raw[8:12] + "-" + raw[12:]
	now := s.deps.Now()
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return Attempt{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if err = q.LockDeveloperAttemptCapacity(ctx); err != nil {
		return Attempt{}, err
	}
	if err = q.PruneExpiredDeveloperAttempts(ctx, pgtype.Timestamptz{Time: now, Valid: true}); err != nil {
		return Attempt{}, err
	}
	count, err := q.CountActiveDeveloperAttempts(ctx, pgtype.Timestamptz{Time: now, Valid: true})
	if err != nil {
		return Attempt{}, err
	}
	if count >= MaxPendingAttempts {
		return Attempt{}, ErrSlowDown
	}
	err = q.CreateDeveloperAttempt(ctx, sqlc.CreateDeveloperAttemptParams{DeviceHash: hash(device), UserCodeHash: codeHash(display), DeviceName: name, Scopes: requested, ExpiresAt: now.Add(10 * time.Minute), NextPollAt: now})
	if err != nil {
		return Attempt{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Attempt{}, err
	}
	return Attempt{DeviceCode: device, UserCode: display, ExpiresIn: 600, Interval: 5}, err
}

// effective checks current membership and exit state on every request. The
// browser approval and issued grant independently constrain this intersection.
func (s *Service) effective(ctx context.Context, db sqlc.DBTX, user, store uuid.UUID, requested []string) ([]string, error) {
	out, _, err := s.effectiveAccess(ctx, db, user, store, requested)
	return out, err
}

// scopePermissions is the Admin permission each scope needs, as the Admin
// guards the same action: reading themes, saving them, and previewing a
// revision (createPreviewSession needs themes.write).
var scopePermissions = map[string]string{"theme.read": "themes.read", "theme.write": "themes.write", "theme.preview": "themes.write", "theme.publish": "themes.write"}

func (s *Service) effectiveAccess(ctx context.Context, db sqlc.DBTX, user, store uuid.UUID, requested []string) ([]string, accounts.Access, error) {
	row, err := sqlc.New(db).DeveloperOwner(ctx, user)
	if err != nil {
		return nil, accounts.Access{}, err
	}
	if row.Exiting {
		return nil, accounts.Access{}, ErrUnauthorized
	}
	access := accounts.Access{}
	if row.Owner {
		access = accounts.Access{UserID: user, StoreID: store, Role: "owner"}
	} else if s.deps.ResolveMember != nil {
		access, err = s.deps.ResolveMember(ctx, db, user, store)
		if err != nil {
			return nil, accounts.Access{}, err
		}
	}
	if access.StoreID != store || access.UserID != user || store == uuid.Nil {
		return nil, accounts.Access{}, ErrUnauthorized
	}
	out := make([]string, 0, len(requested))
	for _, scope := range requested {
		if required, ok := scopePermissions[scope]; ok && access.Can(required) {
			out = append(out, scope)
		}
	}
	if len(out) == 0 {
		return nil, accounts.Access{}, ErrUnauthorized
	}
	return out, access, nil
}
func (s *Service) Decide(ctx context.Context, user, store uuid.UUID, code string, approve bool) error {
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	a, err := q.LockDeveloperUserCode(ctx, codeHash(code))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrClosed
	}
	if err != nil {
		return err
	}
	if a.State != "pending" || !a.ExpiresAt.After(s.deps.Now()) {
		return ErrClosed
	}
	state := "denied"
	hasStore := store != uuid.Nil
	if approve {
		allowed, err := s.effective(ctx, tx, user, store, a.Scopes)
		if err != nil {
			return err
		}
		if len(allowed) != len(a.Scopes) {
			return ErrUnauthorized
		}
		state = "approved"
	}
	err = q.DecideDeveloperAttempt(ctx, sqlc.DecideDeveloperAttemptParams{
		DeviceHash: a.DeviceHash,
		State:      state,
		UserID:     pgtype.UUID{Bytes: user, Valid: hasStore},
	})
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (s *Service) Poll(ctx context.Context, device string) (Tokens, error) {
	if len(device) != 43 {
		return Tokens{}, ErrClosed
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return Tokens{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	a, err := q.LockDeveloperAttempt(ctx, hash(device))
	if errors.Is(err, pgx.ErrNoRows) {
		return Tokens{}, ErrClosed
	}
	if err != nil {
		return Tokens{}, err
	}
	now := s.deps.Now()
	if !a.ExpiresAt.After(now) || a.State == "denied" || a.State == "consumed" {
		return Tokens{}, ErrClosed
	}
	waitErr := ErrPending
	interval := a.IntervalSeconds
	if a.NextPollAt.After(now) {
		waitErr = ErrSlowDown
		interval = min(60, interval+5)
	}
	if err = q.PollDeveloperAttempt(ctx, sqlc.PollDeveloperAttemptParams{DeviceHash: a.DeviceHash, NextPollAt: now.Add(time.Duration(interval) * time.Second), IntervalSeconds: interval}); err != nil {
		return Tokens{}, err
	}
	if waitErr == ErrSlowDown || a.State == "pending" {
		if err = tx.Commit(ctx); err != nil {
			return Tokens{}, err
		}
		return Tokens{}, waitErr
	}
	user := uuid.UUID(a.UserID.Bytes)
	store, err := q.InstanceID(ctx)
	if err != nil {
		return Tokens{}, err
	}
	allowed, err := s.effective(ctx, tx, user, store, a.Scopes)
	if err != nil {
		return Tokens{}, err
	}
	token, err := newTokens(uuid.New(), store, allowed)
	if err != nil {
		return Tokens{}, err
	}
	err = q.CreateDeveloperGrant(ctx, sqlc.CreateDeveloperGrantParams{ID: token.DeviceID, UserID: user, DeviceName: a.DeviceName, Scopes: allowed, AccessHash: hash(token.AccessToken), RefreshHash: hash(token.RefreshToken), AccessExpiresAt: now.Add(15 * time.Minute), ExpiresAt: now.Add(30 * 24 * time.Hour), CreatedAt: now})
	if err != nil {
		return Tokens{}, err
	}
	if err = q.RememberDeveloperRefresh(ctx, sqlc.RememberDeveloperRefreshParams{TokenHash: hash(token.RefreshToken), GrantID: token.DeviceID}); err != nil {
		return Tokens{}, err
	}
	if err = q.ConsumeDeveloperAttempt(ctx, a.DeviceHash); err != nil {
		return Tokens{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Tokens{}, err
	}
	return token, nil
}
func newTokens(id, store uuid.UUID, scopes []string) (Tokens, error) {
	access, err := secret()
	if err != nil {
		return Tokens{}, err
	}
	refresh, err := secret()
	if err != nil {
		return Tokens{}, err
	}
	return Tokens{AccessToken: access, RefreshToken: refresh, ExpiresIn: 900, DeviceID: id, StoreID: store, Scopes: scopes}, nil
}
func (s *Service) Authorize(ctx context.Context, token, required string) (Identity, error) {
	id, _, err := s.authorize(ctx, token, required)
	return id, err
}

func (s *Service) authorize(ctx context.Context, token, required string) (Identity, accounts.Access, error) {
	if len(token) != 43 || !slices.Contains(scopes, required) {
		return Identity{}, accounts.Access{}, ErrUnauthorized
	}
	g, err := sqlc.New(s.deps.DB).GetDeveloperAccess(ctx, hash(token))
	if errors.Is(err, pgx.ErrNoRows) {
		return Identity{}, accounts.Access{}, ErrUnauthorized
	}
	if err != nil {
		return Identity{}, accounts.Access{}, err
	}
	now := s.deps.Now()
	if g.Revoked || !g.ExpiresAt.After(now) || !g.AccessExpiresAt.After(now) {
		return Identity{}, accounts.Access{}, ErrUnauthorized
	}
	store, err := sqlc.New(s.deps.DB).InstanceID(ctx)
	if err != nil {
		return Identity{}, accounts.Access{}, err
	}
	allowed, access, err := s.effectiveAccess(ctx, s.deps.DB, g.UserID, store, g.Scopes)
	if err != nil {
		return Identity{}, accounts.Access{}, err
	}
	if !slices.Contains(allowed, required) {
		return Identity{}, accounts.Access{}, ErrUnauthorized
	}
	return Identity{DeviceID: g.ID, UserID: g.UserID, StoreID: store, Scopes: allowed}, access, nil
}

// AuthorizePermission is Authorize for an operation the Admin also guards
// with permission: the bearer's user must still hold it in the store.
func (s *Service) AuthorizePermission(ctx context.Context, token, required, permission string) (Identity, error) {
	id, access, err := s.authorize(ctx, token, required)
	if err != nil {
		return Identity{}, err
	}
	if !access.Can(permission) {
		return Identity{}, ErrUnauthorized
	}
	return id, nil
}
func (s *Service) Refresh(ctx context.Context, raw string) (Tokens, error) {
	if len(raw) != 43 {
		return Tokens{}, ErrUnauthorized
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return Tokens{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	g, err := q.LockDeveloperRefresh(ctx, hash(raw))
	if errors.Is(err, pgx.ErrNoRows) {
		return Tokens{}, ErrUnauthorized
	}
	if err != nil {
		return Tokens{}, err
	}
	now := s.deps.Now()
	if !bytes.Equal(g.RefreshHash, hash(raw)) {
		if err = q.RevokeDeveloperGrant(ctx, g.ID); err != nil {
			return Tokens{}, err
		}
		if err = tx.Commit(ctx); err != nil {
			return Tokens{}, err
		}
		return Tokens{}, ErrUnauthorized
	}
	if g.Revoked || !g.ExpiresAt.After(now) {
		return Tokens{}, ErrUnauthorized
	}
	store, err := q.InstanceID(ctx)
	if err != nil {
		return Tokens{}, err
	}
	allowed, err := s.effective(ctx, tx, g.UserID, store, g.Scopes)
	if err != nil {
		return Tokens{}, err
	}
	token, err := newTokens(g.ID, store, allowed)
	if err != nil {
		return Tokens{}, err
	}
	expiry := now.Add(15 * time.Minute)
	if expiry.After(g.ExpiresAt) {
		expiry = g.ExpiresAt
	}
	token.ExpiresIn = int(expiry.Sub(now).Seconds())
	if err = q.RememberDeveloperRefresh(ctx, sqlc.RememberDeveloperRefreshParams{TokenHash: hash(token.RefreshToken), GrantID: g.ID}); err != nil {
		return Tokens{}, err
	}
	if err = q.RotateDeveloperGrant(ctx, sqlc.RotateDeveloperGrantParams{ID: g.ID, AccessHash: hash(token.AccessToken), RefreshHash: hash(token.RefreshToken), AccessExpiresAt: expiry, LastUsedAt: now}); err != nil {
		return Tokens{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Tokens{}, err
	}
	return token, nil
}
func (s *Service) Revoke(ctx context.Context, user, id uuid.UUID) error {
	affected, err := sqlc.New(s.deps.DB).RevokeOwnDeveloperGrant(ctx, sqlc.RevokeOwnDeveloperGrantParams{ID: id, UserID: user})
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrUnauthorized
	}
	return nil
}
func (s *Service) Devices(ctx context.Context, user uuid.UUID) ([]Device, error) {
	rows, err := sqlc.New(s.deps.DB).ListDeveloperGrants(ctx, user)
	if err != nil {
		return nil, err
	}
	out := make([]Device, 0, len(rows))
	for _, r := range rows {
		out = append(out, Device{ID: r.ID, StoreID: r.StoreID, Name: r.DeviceName, Scopes: r.Scopes, CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt, ExpiresAt: r.ExpiresAt, Revoked: r.Revoked})
	}
	return out, nil
}

// Inspect supplies only the display facts a signed-in browser must approve.
type Approval struct {
	Name      string    `json:"name"`
	Scopes    []string  `json:"scopes"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (s *Service) Inspect(ctx context.Context, code string) (Approval, error) {
	a, err := sqlc.New(s.deps.DB).LockDeveloperUserCode(ctx, codeHash(code))
	if errors.Is(err, pgx.ErrNoRows) {
		return Approval{}, ErrClosed
	}
	if err != nil {
		return Approval{}, err
	}
	if a.State != "pending" || !a.ExpiresAt.After(s.deps.Now()) {
		return Approval{}, ErrClosed
	}
	return Approval{Name: a.DeviceName, Scopes: a.Scopes, ExpiresAt: a.ExpiresAt}, nil
}
