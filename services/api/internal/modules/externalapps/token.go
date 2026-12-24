package externalapps

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/externalapp"
)

var (
	ErrInvalidGrant = errors.New("invalid grant")
	errRevoked      = errors.New("commit family revocation")
	verifierPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
)

type TokenRequest struct {
	Resource                                                           string
	GrantType, ClientID, Code, CodeVerifier, RedirectURI, RefreshToken string
}

type TokenResponse struct {
	AccessToken    string    `json:"access_token"`
	TokenType      string    `json:"token_type"`
	ExpiresIn      int       `json:"expires_in"`
	RefreshToken   string    `json:"refresh_token"`
	Scope          string    `json:"scope"`
	StoreID        uuid.UUID `json:"store_id"`
	InstallationID uuid.UUID `json:"installation_id"`
	APIBase        string    `json:"api_base"`
}

var encoding = base64.RawURLEncoding.Strict()

func (s *Service) ValidTokenRequest(r TokenRequest) bool {
	if r.Resource != "" && r.Resource != s.issuer+"/mcp" {
		return false
	}
	if _, err := externalapp.ParseClientID(r.ClientID, s.fetch.development); err != nil {
		return false
	}
	switch r.GrantType {
	case "authorization_code":
		if !challengePattern.MatchString(r.Code) || !verifierPattern.MatchString(r.CodeVerifier) || r.RefreshToken != "" || r.RedirectURI == "" || len(r.RedirectURI) > externalapp.MaxMetadataBytes {
			return false
		}
		u, err := url.Parse(r.RedirectURI)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" || strings.ContainsAny(r.RedirectURI, "#\\ ") {
			return false
		}
		_, err = encoding.DecodeString(r.Code)
		return err == nil
	case "refresh_token":
		if len(r.RefreshToken) != 70 || !strings.HasPrefix(r.RefreshToken, "mq_rt_") || r.Code != "" || r.CodeVerifier != "" || r.RedirectURI != "" {
			return false
		}
		b, err := encoding.DecodeString(r.RefreshToken[6:])
		return err == nil && len(b) == 48
	}
	return false
}

func (s *Service) Token(ctx context.Context, r TokenRequest) (TokenResponse, error) {
	if !s.ValidTokenRequest(r) {
		return TokenResponse{}, ErrInvalidGrant
	}
	if s.issuer == "" {
		return TokenResponse{}, ErrOrigin
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return TokenResponse{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if _, err = q.LockIntegrationStore(ctx); err != nil {
		return TokenResponse{}, err
	}
	active, err := q.ExternalAppStoreActive(ctx)
	if err != nil {
		return TokenResponse{}, err
	}
	if !active.Bool {
		return TokenResponse{}, ErrInvalidGrant
	}
	clock, err := q.ExternalAppClock(ctx)
	if err != nil {
		return TokenResponse{}, err
	}
	var pair TokenResponse
	if r.GrantType == "authorization_code" {
		pair, err = s.exchange(ctx, q, r, clock)
	} else {
		pair, err = s.rotate(ctx, q, r, clock)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return TokenResponse{}, ErrInvalidGrant
	}
	// Only an audited revocation commits a rejected grant.
	if errors.Is(err, errRevoked) {
		if err = tx.Commit(ctx); err != nil {
			return TokenResponse{}, err
		}
		return TokenResponse{}, ErrInvalidGrant
	}
	if err != nil {
		return TokenResponse{}, err
	}
	pair.StoreID, err = q.InstanceID(ctx)
	if err != nil {
		return TokenResponse{}, err
	}
	pair.APIBase = s.issuer + "/api/public/v1"
	if err = tx.Commit(ctx); err != nil {
		return TokenResponse{}, err
	}
	if r.GrantType == "authorization_code" {
		s.wakeReleases(pair.InstallationID)
	}
	return pair, nil
}

func newPair(family []byte, scopes []string, resource string) TokenResponse {
	prefix := "mq_at_"
	if resource != "" {
		prefix = "mq_mc_"
	}
	var raw [48]byte
	copy(raw[:16], family)
	rand.Read(raw[16:])
	return TokenResponse{AccessToken: prefix + randomSecret(32), RefreshToken: "mq_rt_" + encoding.EncodeToString(raw[:]), TokenType: "Bearer", ExpiresIn: 3600, Scope: strings.Join(scopes, " ")}
}

func replaceAccess(ctx context.Context, q *sqlc.Queries, a sqlc.ExternalApp, p TokenResponse, now time.Time) error {
	n, err := q.ReplaceExternalAppAccess(ctx, sqlc.ReplaceExternalAppAccessParams{ID: a.TokenID, TokenHash: digest(p.AccessToken), ExpiresAt: now.Add(time.Hour), Name: a.Name, Scopes: a.Scopes})
	if err == nil && n != 1 {
		return ErrInvalidGrant
	}
	return err
}

func (s *Service) rotate(ctx context.Context, q *sqlc.Queries, r TokenRequest, now pgtype.Timestamptz) (TokenResponse, error) {
	raw, _ := encoding.DecodeString(r.RefreshToken[6:])
	family := raw[:16]
	a, err := q.LockExternalAppByFamily(ctx, digest(string(family)))
	if err != nil {
		return TokenResponse{}, err
	}
	if a.ClientID != r.ClientID || a.State != "installed" || a.CredentialState != "active" {
		return TokenResponse{}, ErrInvalidGrant
	}
	var manifest externalapp.Manifest
	// An omitted refresh resource inherits the approved audience, even
	// when the client uses a generic OAuth library. Never switch channels.
	if json.Unmarshal(a.Metadata, &manifest) != nil || (r.Resource != "" && manifest.Resource != r.Resource) || (manifest.Resource != "" && manifest.Resource != s.issuer+"/mcp") {
		return TokenResponse{}, ErrInvalidGrant
	}
	hash := digest(r.RefreshToken)
	var previous []byte
	switch {
	case subtle.ConstantTimeCompare(hash, a.RefreshHash) == 1:
		previous = a.RefreshHash
	case subtle.ConstantTimeCompare(hash, a.PreviousRefreshHash) == 1 && !a.Confirmed && a.RotatedAt.Valid && !now.Time.Before(a.RotatedAt.Time) && now.Time.Before(a.RotatedAt.Time.Add(time.Minute)):
	// One retry replaces the unconfirmed pair. Neither older hash remains retryable.
	default:
		return TokenResponse{}, revoke(ctx, q, a.ID, now, "refresh_token_reuse")
	}
	p := newPair(family, a.Scopes, manifest.Resource)
	p.InstallationID = a.ID
	if err = replaceAccess(ctx, q, a, p, now.Time); err != nil {
		return TokenResponse{}, err
	}
	err = q.RotateExternalAppRefresh(ctx, sqlc.RotateExternalAppRefreshParams{ID: a.ID, RefreshHash: digest(p.RefreshToken), PreviousRefreshHash: previous, RotatedAt: now})
	return p, err
}

func revoke(ctx context.Context, q *sqlc.Queries, id uuid.UUID, now pgtype.Timestamptz, reason string) error {
	n, err := q.RevokeExternalAppCredentials(ctx, sqlc.RevokeExternalAppCredentialsParams{ID: id, RevokedAt: now})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrInvalidGrant
	}
	a, err := q.LockExternalAppByID(ctx, id)
	if err != nil {
		return err
	}
	if err = record(ctx, q, a, a.Scopes, a.Scopes, pgtype.UUID{}, "credentials_revoked", reason); err != nil {
		return err
	}
	return errRevoked
}

func record(ctx context.Context, q *sqlc.Queries, a sqlc.ExternalApp, before, after []string, user pgtype.UUID, action, reason string) error {
	details := map[string]any{"client_id": a.ClientID, "scopes_before": before, "scopes_after": after}
	if reason != "" {
		details["reason"] = reason
	}
	changes, _ := json.Marshal(details)
	return q.InsertAuditEvent(ctx, sqlc.InsertAuditEventParams{UserID: user, Action: "external_app." + action, ResourceType: "external_app", ResourceID: a.ID.String(), Changes: changes, Outcome: "succeeded"})
}
