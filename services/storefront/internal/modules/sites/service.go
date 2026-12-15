// Package sites resolves who a request is for: the store behind a host, the
// preview session behind a preview host and the store's market directory.
// Host authority is read on every origin request. While PostgreSQL cannot be
// reached, the last answer of each of these reads stands in for at most 60
// seconds (package lastgood); previews are not covered.
//
// The Edge Worker resolves hosts from KV; protected origin requests still
// verify ownership against domains.
package sites

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/siteverification"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/storefront/internal/modules/lastgood"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

var (
	ErrUnknownHost    = errors.New("no store on this host")
	ErrPreviewExpired = errors.New("preview session not found or expired")
)

type Deps struct {
	IncludeServicePauses bool
	DB                   *pgxpool.Pool
	OverlayObjects       *assetstore.ThemeObjects
	// Outage is shared with the other reads of DB; nil gives this service its own.
	Outage *lastgood.Outage
}

type Site struct {
	StoreID uuid.UUID
	// Platform is true on <store>.<platform domain>.
	Platform bool
	// Redirect is the store's primary domain when this host is neither the primary nor a domain a
	// market is served on; page requests go there (custom-domains.md "Primary domain").
	Redirect string
	// Password is the storefront password (storefront-password.md).
	Password Password
	saas     bool
}

// Password: with Enabled, shoppers enter with Password; Token signs their admission cookie and is
// replaced on every change, which ends earlier admissions.
type Password struct {
	Enabled bool
	Value   string
	Message string
	Token   []byte
}

// ProtectedPlatform identifies a password-protected SaaS platform host.
func (s Site) ProtectedPlatform() bool { return s.saas && s.Platform && s.Password.Enabled }

// Indexable identifies hosts that can advertise public storefront pages.
func (s Site) Indexable() bool { return s.Redirect == "" && !s.ProtectedPlatform() }

type Preview struct {
	CustomDataGrant string
	RevisionID      uuid.UUID
	PinnedVersion   int64
	ID              uuid.UUID
	StoreID         uuid.UUID
	ThemeID         uuid.UUID
	Kind            string
	Overlay         map[string][]byte
	Sequence        int64
}

type Service struct {
	deps Deps
	// What each read last answered, for while PostgreSQL cannot be reached.
	lastHosts        *lastgood.Memory[string, Site]
	lastGenerations  *lastgood.Memory[uuid.UUID, int64]
	lastVerification *lastgood.Memory[uuid.UUID, []siteverification.Tag]
	lastContainers   *lastgood.Memory[uuid.UUID, string]
	lastMarketing    *lastgood.Memory[uuid.UUID, bool]
	lastMeta         *lastgood.Memory[uuid.UUID, bool]
	lastDomains      *lastgood.Memory[uuid.UUID, []string]
	lastDirectories  *lastgood.Memory[uuid.UUID, *data.MarketDirectory]
}

// remembered bounds each kind of read's memory, like the connection cache.
const remembered = 10000

func New(deps Deps) *Service {
	if deps.Outage == nil {
		deps.Outage = &lastgood.Outage{}
	}
	return &Service{
		deps:             deps,
		lastHosts:        lastgood.New[string, Site](deps.Outage, "host", remembered),
		lastGenerations:  lastgood.New[uuid.UUID, int64](deps.Outage, "cache generation", remembered),
		lastVerification: lastgood.New[uuid.UUID, []siteverification.Tag](deps.Outage, "domain verification tags", remembered),
		lastContainers:   lastgood.New[uuid.UUID, string](deps.Outage, "Google tag container", remembered),
		lastMarketing:    lastgood.New[uuid.UUID, bool](deps.Outage, "Email marketing switch", remembered),
		lastMeta:         lastgood.New[uuid.UUID, bool](deps.Outage, "Meta conversions switch", remembered),
		lastDomains:      lastgood.New[uuid.UUID, []string](deps.Outage, "market domains", remembered),
		lastDirectories:  lastgood.New[uuid.UUID, *data.MarketDirectory](deps.Outage, "market directory", remembered),
	}
}

type requestMemoKey struct{}

type hostMemoEntry struct {
	site Site
	err  error
}

type genMemoEntry struct {
	gen int64
	err error
}

type requestMemo struct {
	mu    sync.Mutex
	hosts map[string]hostMemoEntry
	gens  map[uuid.UUID]genMemoEntry
}

// WithRequestCache attaches a per-HTTP-request memoizer for Host and Generation
// lookups so multiple middleware/handlers in the same request do not repeat
// identical database queries while preserving fresh authority across requests.
func WithRequestCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		memo := &requestMemo{
			hosts: map[string]hostMemoEntry{},
			gens:  map[uuid.UUID]genMemoEntry{},
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestMemoKey{}, memo)))
	})
}

// Host resolves current ownership and pause state without a stale cross-request cache.
func (s *Service) Host(ctx context.Context, host string) (Site, error) {
	if _, ok := CurrentPreview(ctx); ok {
		return Site{}, ErrUnknownHost
	}
	memo, _ := ctx.Value(requestMemoKey{}).(*requestMemo)
	if memo != nil {
		memo.mu.Lock()
		entry, ok := memo.hosts[host]
		memo.mu.Unlock()
		if ok {
			return entry.site, entry.err
		}
	}
	site, err := s.hostUncached(ctx, host)
	if memo != nil && (err == nil || errors.Is(err, ErrUnknownHost)) {
		memo.mu.Lock()
		memo.hosts[host] = hostMemoEntry{site: site, err: err}
		memo.mu.Unlock()
	}
	return site, err
}

func (s *Service) hostUncached(ctx context.Context, host string) (Site, error) {

	// An unknown, paused or released host is a definite answer and is never remembered.
	return s.lastHosts.Read(ctx, host, func(ctx context.Context) (Site, error) {
		row, err := sqlc.New(s.deps.DB).GetDomain(ctx, sqlc.GetDomainParams{Host: host, IncludeServicePauses: s.deps.IncludeServicePauses})
		if errors.Is(err, pgx.ErrNoRows) {
			return Site{}, ErrUnknownHost
		}
		if err != nil {
			return Site{}, err
		}
		return Site{StoreID: row.StoreID, Platform: row.Kind == "platform", Redirect: row.PrimaryHost, saas: s.deps.IncludeServicePauses,
			Password: Password{Enabled: row.PasswordEnabled, Value: row.Password, Message: row.PasswordMessage, Token: row.PasswordToken}}, nil
	})
}

// Preview reads the session behind a preview token. Never cached: every
// render must see the latest overlay and sequence.
func (s *Service) Preview(ctx context.Context, token string) (Preview, error) {
	if p, ok := CurrentPreview(ctx); ok {
		if p.token != token {
			return Preview{}, ErrPreviewExpired
		}
		return p.Preview, nil
	}
	return s.loadPreview(ctx, token, true)
}

func (s *Service) loadPreview(ctx context.Context, token string, overlayNeeded bool) (Preview, error) {
	hash := sha256.Sum256([]byte(token))
	row, err := sqlc.New(s.deps.DB).GetPreviewSessionByToken(ctx, sqlc.GetPreviewSessionByTokenParams{OmitOverlay: !overlayNeeded, TokenHash: hash[:], IncludeServicePauses: s.deps.IncludeServicePauses})
	if errors.Is(err, pgx.ErrNoRows) {
		return Preview{}, ErrPreviewExpired
	}
	if err != nil {
		return Preview{}, err
	}
	if !overlayNeeded {
		return Preview{ID: row.ID, StoreID: row.StoreID}, nil
	}
	body := row.Overlay
	if row.OverlayObjectID.Valid {
		if s.deps.OverlayObjects == nil || len(row.OverlaySha256) != sha256.Size {
			return Preview{}, fmt.Errorf("preview overlay object unavailable")
		}
		body, err = s.deps.OverlayObjects.Read(ctx, assetstore.ThemeObjectRef{
			Kind: assetstore.ThemeFile, Generation: uuid.UUID(row.OverlayObjectID.Bytes),
			Hash: [sha256.Size]byte(row.OverlaySha256), Size: row.OverlaySize,
		})
		if err != nil {
			return Preview{}, fmt.Errorf("read preview overlay: %w", err)
		}
	}
	var files map[string]string
	if err := json.Unmarshal(body, &files); err != nil {
		return Preview{}, fmt.Errorf("preview overlay: %w", err)
	}
	overlay := make(map[string][]byte, len(files))
	for p, body := range files {
		overlay[p] = []byte(body)
	}
	return Preview{CustomDataGrant: row.CustomDataGrant, RevisionID: uuid.UUID(row.RevisionID.Bytes), PinnedVersion: row.PinnedVersion, ID: row.ID, StoreID: row.StoreID, ThemeID: row.ThemeID, Kind: row.Kind, Overlay: overlay, Sequence: row.Sequence}, nil
}

// ThemeVersion reads a theme's current version (preview of an unpublished
// theme always renders what was last saved).
func (s *Service) ThemeVersion(ctx context.Context, storeID, themeID uuid.UUID) (int64, error) {
	row, err := sqlc.New(s.deps.DB).GetTheme(ctx, themeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrPreviewExpired
	}
	return row.Version, err
}

// Generation is read at origin cache access, so each instance immediately
// stops sharing old in-flight loads after a durable invalidation.
func (s *Service) Generation(ctx context.Context, id uuid.UUID) (int64, error) {
	memo, _ := ctx.Value(requestMemoKey{}).(*requestMemo)
	if memo != nil {
		memo.mu.Lock()
		entry, ok := memo.gens[id]
		memo.mu.Unlock()
		if ok {
			return entry.gen, entry.err
		}
	}
	gen, err := s.lastGenerations.Read(ctx, id, func(ctx context.Context) (int64, error) {
		return sqlc.New(s.deps.DB).GetCacheGeneration(ctx)
	})
	if memo != nil && err == nil {
		memo.mu.Lock()
		memo.gens[id] = genMemoEntry{gen: gen}
		memo.mu.Unlock()
	}
	return gen, err
}

func (s *Service) VerificationTags(ctx context.Context, id uuid.UUID) ([]siteverification.Tag, error) {
	return s.lastVerification.Read(ctx, id, func(ctx context.Context) ([]siteverification.Tag, error) {
		rows, err := sqlc.New(s.deps.DB).VerificationTags(ctx)
		if err != nil {
			return nil, err
		}
		tags := make([]siteverification.Tag, 0, len(rows))
		for _, r := range rows {
			tags = append(tags, siteverification.Tag{Name: r.Name, Content: r.Content})
		}
		return tags, nil
	})
}

func (s *Service) GoogleTagContainer(ctx context.Context, id uuid.UUID) (string, error) {
	return s.lastContainers.Read(ctx, id, func(ctx context.Context) (string, error) {
		return sqlc.New(s.deps.DB).GoogleTagContainer(ctx)
	})
}

// MarketDirectory is the storefront market directory derived from the store's own markets document, read on
// every request (a primary-key read; a cached copy would let the outage memory outlive its minute). A store
// without markets has an empty directory: its default market, no prefixes.
func (s *Service) MarketDirectory(ctx context.Context, id uuid.UUID) (*data.MarketDirectory, error) {
	return s.lastDirectories.Read(ctx, id, func(ctx context.Context) (*data.MarketDirectory, error) {
		row, err := sqlc.New(s.deps.DB).CatalogStock().NativeMarkets(ctx)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		return markets.BuildDirectory(row.Markets)
	})
}

func (s *Service) MarketDomains(ctx context.Context, id uuid.UUID) ([]string, error) {
	return s.lastDomains.Read(ctx, id, func(ctx context.Context) ([]string, error) {
		return sqlc.New(s.deps.DB).ListMarketDomains(ctx)
	})
}

func (s *Service) MetaConversionsEnabled(ctx context.Context, id uuid.UUID) (bool, error) {
	// Through the outage memory, like the Google tag container: a database that hangs is found unreachable once,
	// not once per read (docs/plan/2026-11-27-storefront-db-outage.md).
	return s.lastMeta.Read(ctx, id, func(ctx context.Context) (bool, error) {
		return sqlc.New(s.deps.DB).MetaConversionsEnabled(ctx)
	})
}

func (s *Service) EmailMarketingEnabled(ctx context.Context, id uuid.UUID) (bool, error) {
	return s.lastMarketing.Read(ctx, id, func(ctx context.Context) (bool, error) { return sqlc.New(s.deps.DB).EmailMarketingEnabled(ctx) })
}
