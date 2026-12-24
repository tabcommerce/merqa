package externalapps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/externalapp"
)

const maxLaunches = 1024

var (
	ErrEmbed      = errors.New("app has no approved cross-origin Admin entry")
	ErrLaunchBusy = errors.New("too many active app logins")
)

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
	Ticket         string    `json:"ticket"`
	ExpiresAt      time.Time `json:"expires_at"`
}

type AppSessionRequest struct {
	Action, Credential, Nonce, ClientID, AccessToken string
}

type AppSessionResponse struct {
	Issuer         string    `json:"issuer"`
	ClientID       string    `json:"client_id"`
	StoreID        uuid.UUID `json:"store_id"`
	InstallationID uuid.UUID `json:"installation_id"`
	UserID         uuid.UUID `json:"user_id"`
	Role           string    `json:"role"`
	Nonce          string    `json:"nonce"`
	ExpiresAt      time.Time `json:"expires_at"`
	SessionToken   string    `json:"session_token,omitempty"`
}

type launchRecord struct {
	identity                                 AppSessionResponse
	loginHash, metadataHash                  [32]byte
	familyHash                               []byte
	membershipRevision, installationRevision int64
	session                                  bool
}

type launchCache struct {
	sync.Mutex
	records map[[32]byte]launchRecord
}

func (c *launchCache) issue(now time.Time, record launchRecord) (string, error) {
	c.Lock()
	defer c.Unlock()
	if c.records == nil {
		c.records = make(map[[32]byte]launchRecord)
	}
	for k, v := range c.records {
		if !now.Before(v.identity.ExpiresAt) {
			delete(c.records, k)
		}
	}
	if len(c.records) >= maxLaunches {
		return "", ErrLaunchBusy
	}
	raw := randomSecret(32)
	c.records[sha256.Sum256([]byte(raw))] = record
	return raw, nil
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
		InstallationID: in.InstallationID, LoginHash: loginHash[:], OwnerID: in.UserID, StoreID: in.StoreID, Launch: true,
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
	identity := AppSessionResponse{
		Issuer: s.issuer, ClientID: row.ClientID, StoreID: in.StoreID, InstallationID: in.InstallationID,
		UserID: in.UserID, Role: "owner", Nonce: in.Nonce, ExpiresAt: deadline(now, time.Minute, row.LoginExpiresAt),
	}
	ticket, err := s.launches.issue(now, launchRecord{
		identity: identity, loginHash: loginHash, metadataHash: sha256.Sum256(row.Metadata),
		familyHash: row.FamilyHash, membershipRevision: row.MembershipRevision, installationRevision: row.InstallationRevision,
	})
	if err != nil {
		return AppLaunch{}, err
	}
	return AppLaunch{
		URL: cfg.Embed.URL, Protocol: cfg.Embed.Protocol, Issuer: s.issuer, ClientID: row.ClientID,
		StoreID: in.StoreID, InstallationID: in.InstallationID, Nonce: in.Nonce, Ticket: ticket, ExpiresAt: identity.ExpiresAt,
	}, nil
}

func (s *Service) ValidAppSessionRequest(in AppSessionRequest) bool {
	return (in.Action == "exchange" || in.Action == "introspect") && validSecret(in.Credential) && validSecret(in.Nonce) &&
		strings.HasPrefix(in.AccessToken, "mq_at_") && s.ValidRevocation(in.ClientID, in.AccessToken)
}

// AppSession checks the live grant on every request. Keep database I/O out
// of the cache lock, then recheck the ticket under lock before consuming it.
func (s *Service) AppSession(ctx context.Context, in AppSessionRequest) (AppSessionResponse, error) {
	var empty AppSessionResponse
	if !s.ValidAppSessionRequest(in) {
		return empty, ErrInvalidGrant
	}
	key := sha256.Sum256([]byte(in.Credential))
	c := &s.launches
	c.Lock()
	record, ok := c.records[key]
	c.Unlock()
	id := record.identity
	if !ok || record.session != (in.Action == "introspect") || id.ClientID != in.ClientID || id.Nonce != in.Nonce ||
		id.Issuer != s.issuer || !s.now().Before(id.ExpiresAt) {
		return empty, ErrInvalidGrant
	}
	row, err := sqlc.New(s.db).ExternalAppLaunchBinding(ctx, sqlc.ExternalAppLaunchBindingParams{
		InstallationID: id.InstallationID, LoginHash: record.loginHash[:], OwnerID: id.UserID, StoreID: id.StoreID, AccessHash: digest(in.AccessToken),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, ErrInvalidGrant
	}
	if err != nil {
		return empty, err
	}
	if row.ClientID != id.ClientID || row.InstallationRevision != record.installationRevision || row.MembershipRevision != record.membershipRevision ||
		!bytes.Equal(row.FamilyHash, record.familyHash) || sha256.Sum256(row.Metadata) != record.metadataHash {
		return empty, ErrInvalidGrant
	}
	c.Lock()
	defer c.Unlock()
	now := s.now()
	if _, ok := c.records[key]; !ok || !now.Before(id.ExpiresAt) || !now.Before(row.LoginExpiresAt) {
		return empty, ErrInvalidGrant
	}
	if record.session {
		return id, nil
	}
	delete(c.records, key)
	record.session = true
	record.identity.ExpiresAt = deadline(now, 5*time.Minute, row.LoginExpiresAt)
	raw := randomSecret(32)
	c.records[sha256.Sum256([]byte(raw))] = record
	out := record.identity
	out.SessionToken = raw
	return out, nil
}
