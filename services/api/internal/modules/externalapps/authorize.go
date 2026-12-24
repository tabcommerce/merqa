package externalapps

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/platform/publichttp"
	"tabcommerce.io/platform/sealedbox"
)

var (
	ErrOwner         = errors.New("only the store owner can authorize an app")
	ErrRedirect      = errors.New("redirect URI is not registered")
	ErrNamespace     = errors.New("namespace is already taken")
	ErrHandle        = errors.New("app handle changed")
	ErrPurging       = errors.New("app data is being purged")
	ErrLimit         = errors.New("installation limit reached")
	ErrChanged       = errors.New("app metadata changed")
	ErrBusy          = errors.New("too many pending authorization codes")
	ErrOrigin        = errors.New("admin origin unavailable")
	statePattern     = regexp.MustCompile(`^[ -~]{1,512}$`)
	challengePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
)

type Service struct {
	releaseWake chan uuid.UUID
	directory   *directoryCache
	sealing     *sealedbox.PrivateKey
	oauth       oauthWindow
	db          *pgxpool.Pool
	issuer      string
	now         func() time.Time
	fetch       *Fetcher
}

func New(db *pgxpool.Pool, origin string, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{releaseWake: make(chan uuid.UUID, 32), db: db, issuer: strings.TrimSuffix(origin, "/"), now: now, fetch: NewFetcher()}
}

type AuthorizationRequest struct {
	Resource            string `json:"resource,omitempty" maxLength:"4096"`
	ResponseType        string `json:"response_type" maxLength:"4096"`
	ClientID            string `json:"client_id" maxLength:"4096"`
	RedirectURI         string `json:"redirect_uri" maxLength:"4096"`
	Scope               string `json:"scope" maxLength:"4096"`
	State               string `json:"state" maxLength:"4096"`
	CodeChallenge       string `json:"code_challenge" maxLength:"4096"`
	CodeChallengeMethod string `json:"code_challenge_method" maxLength:"4096"`
}
type AuthorizationDecision struct {
	TrustDigest string `json:"trust_digest,omitempty" maxLength:"64"`
	AuthorizationRequest
	ManifestDigest string `json:"manifest_digest" maxLength:"4096"`
	Decision       string `json:"decision" enum:"approve,deny"`
}
type AuthorizationResult struct {
	RedirectTo string `json:"redirect_to"`
}
type AuthorizationPreview struct {
	Consent   *AuthorizationConsent   `json:"consent"`
	Rejection *AuthorizationRejection `json:"rejection"`
}
type AuthorizationRejection struct {
	Error        string `json:"error" enum:"invalid_request,unsupported_response_type,invalid_scope"`
	RedirectTo   string `json:"redirect_to"`
	RedirectHost string `json:"redirect_host"`
}
type ConsentCurrent struct {
	State   string     `json:"state" enum:"installed,uninstalled"`
	Scopes  []string   `json:"scopes"`
	PurgeAt *time.Time `json:"purge_at" nullable:"true"`
}
type AppIdentity struct {
	ClientID string  `json:"client_id"`
	Name     string  `json:"name"`
	Host     string  `json:"host"`
	Verified bool    `json:"verified"`
	Revoked  bool    `json:"revoked"`
	IconURL  *string `json:"icon_url" nullable:"true"`
}
type AuthorizationConsent struct {
	TrustDigest string                `json:"trust_digest,omitempty"`
	Embed       *externalapp.Embed    `json:"embed,omitempty"`
	Registry    *externalapp.Registry `json:"registry,omitempty"`
	AppIdentity
	Scopes         []string        `json:"scopes"`
	WebhookHosts   []string        `json:"webhook_hosts"`
	Namespace      *string         `json:"namespace" nullable:"true"`
	RedirectHost   string          `json:"redirect_host"`
	ManifestDigest string          `json:"manifest_digest"`
	Current        *ConsentCurrent `json:"current"`
}
type AppLookup struct {
	AppIdentity
	InstallationID *uuid.UUID `json:"installation_id" nullable:"true"`
	OpenURL        *string    `json:"open_url" nullable:"true"`
}

func displayHost(raw string) string {
	u, _ := url.Parse(raw)
	if u.Port() == "443" && u.Scheme == "https" || u.Port() == "80" && u.Scheme == "http" {
		return u.Hostname()
	}
	return u.Host
}
func (s *Service) appIdentity(clientID, name string) AppIdentity {
	status := s.DirectoryStatus(clientID)
	return AppIdentity{
		ClientID: clientID, Name: name, Host: displayHost(clientID),
		Verified: status.Verified, Revoked: status.Revoked, IconURL: status.IconURL,
	}
}
func (s *Service) document(ctx context.Context, user uuid.UUID, id string) (externalapp.Document, error) {
	if err := requireOwner(ctx, sqlc.New(s.db), user); err != nil {
		return externalapp.Document{}, err
	}
	if s.issuer == "" {
		return externalapp.Document{}, ErrOrigin
	}
	doc, err := s.fetch.Fetch(ctx, id)
	if errors.Is(err, publichttp.ErrUnsafe) || errors.Is(err, context.DeadlineExceeded) {
		return externalapp.Document{}, ErrFetch
	}
	return doc, err
}

// OpenURL attaches only untrusted routing hints. It never authenticates the visitor.
func OpenURL(raw, issuer string, store uuid.UUID) *string {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	values := u.Query()
	values.Set("iss", issuer)
	values.Set("store_id", store.String())
	u.RawQuery = values.Encode()
	link := u.String()
	return &link
}

func (s *Service) Lookup(ctx context.Context, user, store uuid.UUID, id string) (AppLookup, error) {
	s.PurgeDue(ctx)
	d, err := s.document(ctx, user, id)
	if err != nil {
		return AppLookup{}, err
	}
	out := AppLookup{AppIdentity: s.appIdentity(d.ClientID, d.ClientName), OpenURL: OpenURL(d.Merqa.AppURL, s.issuer, store)}
	a, err := sqlc.New(s.db).ExternalAppByClient(ctx, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return AppLookup{}, err
	}
	if a.State == "installed" {
		out.InstallationID = &a.ID
	}
	return out, nil
}

func eligibility(ctx context.Context, q *sqlc.Queries, id, namespace string, now time.Time) (*ConsentCurrent, error) {
	a, err := q.ExternalAppByClient(ctx, id)
	var current *ConsentCurrent
	if err == nil {
		if a.MetafieldNamespace.Valid && a.PurgeAt.Valid && !a.PurgeAt.Time.After(now) {
			return nil, ErrPurging
		}
		if a.MetafieldNamespace.String != namespace && !(a.PurgeAt.Valid && !a.PurgeAt.Time.After(now)) {
			return nil, ErrHandle
		}
		current = &ConsentCurrent{State: a.State, Scopes: a.Scopes}
		if a.State == "installed" {
			return current, nil
		}
		current.Scopes = []string{}
		current.PurgeAt = &a.PurgeAt.Time
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	limits, err := q.ExternalAppCapacity(ctx, sqlc.ExternalAppCapacityParams{Namespace: namespace, ClientID: id})
	if err != nil {
		return nil, err
	}
	if limits.Conflicts > 0 {
		return nil, ErrNamespace
	}
	if limits.Installed >= 25 {
		return nil, ErrLimit
	}
	return current, nil
}

func (r AuthorizationRequest) validate(allowed string) ([]string, string) {
	if r.ResponseType != "code" {
		return nil, "unsupported_response_type"
	}
	if !statePattern.MatchString(r.State) || r.CodeChallengeMethod != "S256" || !challengePattern.MatchString(r.CodeChallenge) {
		return nil, "invalid_request"
	}
	requested := strings.Split(r.Scope, " ")
	published := strings.Split(allowed, " ")
	for _, scope := range requested {
		if !slices.Contains(published, scope) {
			return nil, "invalid_scope"
		}
	}
	var scopes []string
	for _, scope := range integrations.OwnerScopes {
		if slices.Contains(requested, scope) {
			scopes = append(scopes, scope)
		}
	}
	if len(scopes) == 0 {
		return nil, "invalid_scope"
	}
	return scopes, ""
}

func (s *Service) redirect(r AuthorizationRequest, key, value string) string {
	u, _ := url.Parse(r.RedirectURI)
	q := u.Query()
	q.Del("code")
	q.Del("error")
	q.Del("state")
	q.Set(key, value)
	q.Set("iss", s.issuer)
	if statePattern.MatchString(r.State) {
		q.Set("state", r.State)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func namespace(handle string) string {
	if handle == "" {
		return ""
	}
	return "app_" + handle
}

func (s *Service) preview(ctx context.Context, user uuid.UUID, r AuthorizationRequest) (AuthorizationPreview, externalapp.Document, error) {
	var p AuthorizationPreview
	d, err := s.document(ctx, user, r.ClientID)
	if err != nil {
		return p, d, err
	}
	if !slices.Contains(d.RedirectURIs, r.RedirectURI) {
		return p, d, ErrRedirect
	}
	ns := namespace(d.Merqa.Handle)
	s.PurgeDue(ctx)
	current, err := eligibility(ctx, sqlc.New(s.db), r.ClientID, ns, s.now())
	if err != nil {
		return p, d, err
	}
	host := displayHost(r.RedirectURI)
	if d.Resource == "mcp" {
		// A public CIMD client never gets the full scope catalog by omission.
		// Normal validation still checks this against its declared ceiling.
		if r.Scope == "" {
			r.Scope = "support.read"
		}
		if r.Resource == "" {
			r.Resource = s.issuer + "/mcp"
		}
	}
	if r.Resource != "" {
		if r.Resource != s.issuer+"/mcp" || s.issuer == "" {
			p.Rejection = &AuthorizationRejection{"invalid_request", s.redirect(r, "error", "invalid_request"), host}
			return p, d, nil
		}
		d.Resource = r.Resource
		d.Snapshot, err = json.Marshal(d.Manifest)
		if err != nil || len(d.Snapshot) > externalapp.MaxMetadataBytes {
			return p, d, externalapp.ErrManifest
		}
		d.Digest = sha256.Sum256(d.Snapshot)
	}
	scopes, problem := r.validate(d.Scope)
	if problem != "" {
		p.Rejection = &AuthorizationRejection{problem, s.redirect(r, "error", problem), host}
		return p, d, nil
	}
	p.Consent = &AuthorizationConsent{AppIdentity: s.appIdentity(d.ClientID, d.ClientName), Scopes: scopes, WebhookHosts: append([]string{}, d.Merqa.WebhookHosts...), RedirectHost: host, ManifestDigest: hex.EncodeToString(d.Digest[:]), Current: current}
	if d.Merqa.Registry != nil || d.Merqa.Embed != nil {
		// Older Admin builds cannot present publisher trust or an embedded origin.
		// Require an acknowledgement distinct from the legacy manifest digest.
		p.Consent.TrustDigest = hex.EncodeToString(digest("merqa/extension-consent/v1\x00" + string(d.Snapshot)))
		p.Consent.Embed = d.Merqa.Embed
		p.Consent.Registry = d.Merqa.Registry
	}
	if ns != "" {
		p.Consent.Namespace = &ns
	}
	return p, d, nil
}
func (s *Service) Preview(ctx context.Context, user uuid.UUID, r AuthorizationRequest) (AuthorizationPreview, error) {
	p, d, err := s.preview(ctx, user, r)
	if err == nil && p.Consent != nil {
		s.refreshDirectory(ctx)
		p.Consent.AppIdentity = s.appIdentity(d.ClientID, d.ClientName)
	}
	return p, err
}

func randomSecret(size int) string {
	b := make([]byte, size)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
func digest(raw string) []byte {
	h := sha256.Sum256([]byte(raw))
	return h[:]
}

func (s *Service) Decide(ctx context.Context, user uuid.UUID, in AuthorizationDecision) (AuthorizationResult, error) {
	var empty AuthorizationResult
	r := in.AuthorizationRequest
	p, d, err := s.preview(ctx, user, r)
	if err != nil {
		return empty, err
	}
	if p.Rejection != nil {
		return AuthorizationResult{p.Rejection.RedirectTo}, nil
	}
	if in.Decision != "approve" {
		return AuthorizationResult{s.redirect(r, "error", "access_denied")}, nil
	}
	if in.ManifestDigest != p.Consent.ManifestDigest || in.TrustDigest != p.Consent.TrustDigest {
		return empty, ErrChanged
	}
	code := randomSecret(32)
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockIntegrationStore(ctx); err != nil {
			return err
		}
		if _, err := q.LockExternalAppOwner(ctx, user); errors.Is(err, pgx.ErrNoRows) {
			return ErrOwner
		} else if err != nil {
			return err
		}
		clock, err := q.ExternalAppClock(ctx)
		if err != nil {
			return err
		}
		now := clock.Time
		if _, err := eligibility(ctx, q, r.ClientID, namespace(d.Merqa.Handle), now); err != nil {
			return err
		}
		if err := q.DeleteExpiredExternalAppCodes(ctx, now); err != nil {
			return err
		}
		if err := q.DeleteUnredeemedAppCodes(ctx, r.ClientID); err != nil {
			return err
		}
		n, err := q.CountExternalAppCodes(ctx)
		if err != nil {
			return err
		}
		if n >= 20 {
			return ErrBusy
		}
		return q.CreateExternalAppCode(ctx, sqlc.CreateExternalAppCodeParams{
			CodeHash: digest(code), ClientID: r.ClientID, RedirectUri: r.RedirectURI, CodeChallenge: r.CodeChallenge, Scopes: p.Consent.Scopes, ConsentedBy: user, Metadata: d.Snapshot, ManifestDigest: d.Digest[:], Verified: p.Consent.Verified, ExpiresAt: now.Add(5 * time.Minute),
		})
	})
	if err != nil {
		return empty, err
	}
	return AuthorizationResult{s.redirect(r, "code", code)}, nil
}

// WithSealing enables app identity signing and destination checks during metadata replacement.
func (s *Service) WithSealing(key *sealedbox.PrivateKey) *Service { s.sealing = key; return s }
