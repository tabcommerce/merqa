package externalapps

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/externalapp"
	appidentity "tabcommerce.io/platform/externalapp/identity"
)

var ErrEmbed = errors.New("app has no approved cross-origin Admin entry")

type LaunchRequest struct {
	UserID, StoreID, InstallationID uuid.UUID
	Login, Nonce                    string
	ExpectedRevision                int64
}

type AppLaunch struct {
	URL            string    `json:"url"`
	Protocol       int       `json:"protocol"`
	Issuer         string    `json:"issuer"`
	ClientID       string    `json:"client_id"`
	StoreID        uuid.UUID `json:"store_id"`
	InstallationID uuid.UUID `json:"installation_id"`
	Nonce          string    `json:"nonce"`
	IDToken        string    `json:"id_token"`
	ExpiresAt      time.Time `json:"expires_at"`
}

func validSecret(raw string) bool {
	if !challengePattern.MatchString(raw) {
		return false
	}
	_, err := encoding.DecodeString(raw)
	return err == nil
}

func effectivePort(u *url.URL) int {
	if u.Port() != "" {
		port, _ := strconv.Atoi(u.Port())
		return port
	}
	if u.Scheme == "https" {
		return 443
	}
	return 80
}

func crossOrigin(issuer, entry string) bool {
	a, err := url.Parse(issuer)
	if err != nil || a.Hostname() == "" || a.User != nil || (a.Scheme != "https" && a.Scheme != "http") {
		return false
	}
	b, err := url.Parse(entry)
	if err != nil || b.Hostname() == "" {
		return false
	}
	if a.Scheme != b.Scheme || effectivePort(a) != effectivePort(b) {
		return true
	}
	if strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	x, ex := netip.ParseAddr(a.Hostname())
	y, ey := netip.ParseAddr(b.Hostname())
	return ex != nil || ey != nil || x != y
}

func deadline(now time.Time, ttl time.Duration, loginExpiry time.Time) time.Time {
	if limit := now.Add(ttl); limit.Before(loginExpiry) {
		return limit
	}
	return loginExpiry
}

func (s *Service) Launch(ctx context.Context, in LaunchRequest) (AppLaunch, error) {
	if in.Login == "" || in.UserID == uuid.Nil || in.StoreID == uuid.Nil {
		return AppLaunch{}, ErrOwner
	}
	if !validSecret(in.Nonce) {
		return AppLaunch{}, ErrInvalidGrant
	}
	loginHash := sha256.Sum256([]byte(in.Login))
	row, err := sqlc.New(s.db).ExternalAppLaunchBinding(ctx, sqlc.ExternalAppLaunchBindingParams{
		InstallationID: in.InstallationID, LoginHash: loginHash[:], UserID: in.UserID, StoreID: in.StoreID, Launch: true,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return AppLaunch{}, ErrNotFound
	}
	if err != nil {
		return AppLaunch{}, err
	}
	if row.InstallationRevision != in.ExpectedRevision {
		return AppLaunch{}, ErrConflict
	}
	cfg, err := externalapp.Capabilities(row.ClientID, row.Metadata, s.fetch.development)
	if err != nil || cfg.Embed == nil || !crossOrigin(s.issuer, cfg.Embed.URL) {
		return AppLaunch{}, ErrEmbed
	}
	now := s.now()
	if !now.Before(row.LoginExpiresAt) {
		return AppLaunch{}, ErrOwner
	}
	if len(integrations.InteractiveScopes(row.Scopes, row.MemberRole, row.Permissions)) == 0 {
		return AppLaunch{}, ErrOwner
	}
	expires := deadline(now, time.Minute, row.LoginExpiresAt).UTC().Truncate(time.Second)
	if !expires.After(now) {
		return AppLaunch{}, ErrOwner
	}
	key, _, err := s.sealing.AppIdentityKeys(in.StoreID, s.issuer)
	if err != nil {
		return AppLaunch{}, err
	}
	issued := jwt.NewNumericDate(now)
	raw, err := appidentity.NewIDToken(key, appidentity.IDTokenClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer: s.issuer, Subject: in.UserID.String(), Audience: jwt.ClaimStrings{row.ClientID},
			ID: uuid.NewString(), IssuedAt: issued, NotBefore: issued, ExpiresAt: jwt.NewNumericDate(expires),
		},
		StoreID: in.StoreID, InstallationID: in.InstallationID, Revision: row.InstallationRevision,
		Role: row.MemberRole, MemberRevision: row.MemberRevision, RoleRevision: row.RoleRevision,
		SessionID: encoding.EncodeToString(row.Sid), Nonce: in.Nonce,
	})
	if err != nil {
		return AppLaunch{}, err
	}
	return AppLaunch{URL: cfg.Embed.URL, Protocol: cfg.Embed.Protocol, Issuer: s.issuer, ClientID: row.ClientID, StoreID: in.StoreID, InstallationID: in.InstallationID, Nonce: in.Nonce, IDToken: raw, ExpiresAt: expires}, nil
}

func (s *Service) JWKS(ctx context.Context) (appidentity.KeySet, error) {
	store, err := sqlc.New(s.db).InstanceID(ctx)
	if err != nil {
		return appidentity.KeySet{}, err
	}
	_, keys, err := s.sealing.AppIdentityKeys(store, s.issuer)
	if err != nil {
		return appidentity.KeySet{}, err
	}
	return appidentity.PublicKeys(keys), nil
}

type OnlineRequest struct {
	ClientID, IDToken, AccessToken string
}
type OnlineResponse struct {
	AccessToken     string    `json:"access_token"`
	TokenType       string    `json:"token_type"`
	IssuedTokenType string    `json:"issued_token_type"`
	ExpiresIn       int       `json:"expires_in"`
	Scope           string    `json:"scope"`
	StoreID         uuid.UUID `json:"store_id"`
	InstallationID  uuid.UUID `json:"installation_id"`
	UserID          uuid.UUID `json:"user_id"`
}

func (s *Service) ValidOnlineRequest(in OnlineRequest) bool {
	return strings.HasPrefix(in.AccessToken, "mq_at_") && s.ValidRevocation(in.ClientID, in.AccessToken) && len(in.IDToken) <= 8192 && strings.Count(in.IDToken, ".") == 2
}

func (s *Service) ExchangeOnline(ctx context.Context, in OnlineRequest) (OnlineResponse, error) {
	var result OnlineResponse
	if !s.ValidOnlineRequest(in) {
		return result, ErrInvalidGrant
	}
	keys, err := s.JWKS(ctx)
	if err != nil {
		return result, err
	}
	c, err := appidentity.VerifyIDToken(keys, in.IDToken, s.issuer, in.ClientID, s.now())
	if err != nil {
		return result, ErrInvalidGrant
	}
	sid, _ := encoding.DecodeString(c.SessionID)
	user := uuid.MustParse(c.Subject)
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockIntegrationStore(ctx); err != nil {
			return err
		}
		row, err := q.ExternalAppLaunchBinding(ctx, sqlc.ExternalAppLaunchBindingParams{UserID: user, StoreID: c.StoreID, InstallationID: c.InstallationID, Sid: sid, AccessHash: digest(in.AccessToken)})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidGrant
		}
		if err != nil {
			return err
		}
		now := s.now()
		if !now.Before(c.ExpiresAt.Time) || row.ClientID != in.ClientID || row.MemberRole != c.Role || row.MemberRevision != c.MemberRevision || row.RoleRevision != c.RoleRevision || row.InstallationRevision != c.Revision {
			return ErrInvalidGrant
		}
		scopes := integrations.InteractiveScopes(row.Scopes, row.MemberRole, row.Permissions)
		expires := deadline(now, 24*time.Hour, row.LoginExpiresAt)
		ttl := int(expires.Sub(now) / time.Second)
		if ttl <= 0 || len(scopes) == 0 {
			return ErrInvalidGrant
		}
		if err = q.DeleteExpiredOnlineGrants(ctx); err != nil {
			return err
		}
		token := "mq_on_" + randomSecret(32)
		n, err := q.SaveOnlineGrant(ctx, sqlc.SaveOnlineGrantParams{
			TokenHash: digest(token), AssertionID: uuid.MustParse(c.ID), LoginHash: row.LoginHash,
			InstallationID: c.InstallationID, InstallationRevision: c.Revision,
			MemberRole: c.Role, MemberRevision: c.MemberRevision, RoleRevision: c.RoleRevision, ExpiresAt: expires,
		})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrInvalidGrant
		}
		// A successful exchange proves receipt of this offline token pair.
		// Subsequent uses of the online grant cannot confirm later rotations.
		if err := q.ConfirmExternalAppAccess(ctx, c.InstallationID); err != nil {
			return err
		}
		result = OnlineResponse{
			AccessToken: token, TokenType: "Bearer", IssuedTokenType: "urn:ietf:params:oauth:token-type:access_token",
			ExpiresIn: ttl, Scope: strings.Join(scopes, " "),
			StoreID: c.StoreID, UserID: user, InstallationID: c.InstallationID,
		}
		return nil
	})
	if err != nil {
		return OnlineResponse{}, err
	}
	return result, nil
}

type AppEntry struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	Revision int64     `json:"revision"`
}

// Entries exposes only the launch coordinates available to this member.
// Launch independently rechecks live session, membership and installation.
func (s *Service) Entries(ctx context.Context, role string, permissions []string) ([]AppEntry, error) {
	rows, err := sqlc.New(s.db).ActiveAppEntries(ctx)
	if err != nil {
		return nil, err
	}
	entries := make([]AppEntry, 0, len(rows))
	for _, r := range rows {
		if len(integrations.InteractiveScopes(r.Scopes, role, permissions)) == 0 {
			continue
		}
		cfg, e := externalapp.Capabilities(r.ClientID, r.Metadata, s.fetch.development)
		if e == nil && cfg.Embed != nil && crossOrigin(s.issuer, cfg.Embed.URL) {
			entries = append(entries, AppEntry{ID: r.ID, Name: r.Name, Revision: r.Revision})
		}
	}
	return entries, nil
}
