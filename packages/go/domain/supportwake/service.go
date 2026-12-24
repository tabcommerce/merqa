// Package supportwake delivers coalesced inbox hints to merchant-operated bots.
package supportwake

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/domain/supportwake/internal/wakedb"
	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/platform/publichttp"
	"tabcommerce.io/platform/sealedbox"
)

const (
	Dot       = "dot"
	Grok      = "grok"
	EventName = "support.pending"
	maxDotTTL = 7 * 24 * time.Hour
)

var (
	ErrInvalid     = errors.New("invalid support subscription")
	ErrUnavailable = errors.New("support delivery unavailable")
	ErrForbidden   = errors.New("support grant required")
	ErrChallenge   = errors.New("support callback verification failed")
)

type Service struct {
	q    *wakedb.Queries
	key  *sealedbox.PrivateKey
	http *http.Client
}

func New(pool *pgxpool.Pool, key *sealedbox.PrivateKey) *Service {
	return &Service{q: wakedb.New(pool), key: key, http: publichttp.New(false)}
}

// DotID is also used for unsubscribe, which supplies only the callback URL.
func DotID(tokenID uuid.UUID, url string) uuid.UUID {
	return subscriptionID(tokenID, Dot, url)
}

func subscriptionID(tokenID uuid.UUID, kind, url string) uuid.UUID {
	return uuid.NewHash(sha256.New(), tokenID, []byte(kind+"\x00"+EventName+"\x00{}\x00"+url), 8)
}

// An external app may only subscribe URLs on the hosts the owner approved.
func acceptsTarget(kind string, metadata []byte, url string) bool {
	if kind == "owner" {
		return true
	}
	var manifest externalapp.Manifest
	return kind == "app" && json.Unmarshal(metadata, &manifest) == nil && manifest.AcceptsWebhook(url, false)
}

func (s *Service) Subscribe(ctx context.Context, tokenID uuid.UUID, kind, url, secret string, ttl time.Duration) (uuid.UUID, time.Time, error) {
	dst := target{Kind: kind, URL: url, Secret: secret}
	if !dst.valid() || ttl < 0 {
		return uuid.Nil, time.Time{}, ErrInvalid
	}
	if s.key == nil {
		return uuid.Nil, time.Time{}, ErrUnavailable
	}
	grant, err := s.q.ActiveGrant(ctx, tokenID)
	if err != nil {
		return uuid.Nil, time.Time{}, grantError(err)
	}
	if !acceptsTarget(grant.Kind, grant.Metadata, url) {
		return uuid.Nil, time.Time{}, ErrForbidden
	}
	id := subscriptionID(tokenID, kind, url)
	old, err := s.q.ActiveTarget(ctx, wakedb.ActiveTargetParams{ID: id, TokenID: tokenID})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, time.Time{}, ErrUnavailable
	}
	// Retain pending work and in-flight leases only for an identical target.
	// A credential change invalidates replies from the old receiver even
	// when the public subscription ID stays the same.
	var previous []byte
	if err == nil && s.open(old.Target) == dst {
		previous = old.Target
	}
	cached := len(previous) > 0 && old.Verified
	if kind == Dot {
		if ttl == 0 || ttl > maxDotTTL {
			ttl = maxDotTTL
		}
		if !cached && !s.verify(ctx, id, dst) {
			return uuid.Nil, time.Time{}, ErrChallenge
		}
	}
	data, err := json.Marshal(dst)
	if err != nil {
		return uuid.Nil, time.Time{}, ErrInvalid
	}
	sealed, err := s.key.Public().Seal(data)
	if err != nil {
		return uuid.Nil, time.Time{}, ErrUnavailable
	}
	if ttl > 0 {
		grant.ExpiresAt = pgtype.Timestamptz{Time: time.Now().Add(ttl), Valid: true}
	}
	expiry, err := s.q.Subscribe(ctx, wakedb.SubscribeParams{ID: id, TokenID: tokenID, Kind: kind, Target: sealed, Expiry: grant.ExpiresAt, Revision: grant.Revision, Cached: cached, Previous: previous})
	if err != nil {
		return uuid.Nil, time.Time{}, grantError(err)
	}
	return id, expiry.Time.UTC(), nil
}

func grantError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrForbidden
	}
	return ErrUnavailable
}

func (s *Service) open(box []byte) target {
	raw, err := s.key.Open(box)
	var dst target
	if err != nil || json.Unmarshal(raw, &dst) != nil || !dst.valid() {
		return target{}
	}
	return dst
}

func (s *Service) Unsubscribe(ctx context.Context, tokenID, id uuid.UUID) error {
	if err := s.q.Unsubscribe(ctx, wakedb.UnsubscribeParams{TokenID: tokenID, ID: id}); err != nil {
		return ErrUnavailable
	}
	return nil
}
