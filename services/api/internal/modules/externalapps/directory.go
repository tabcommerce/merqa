package externalapps

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/platform/publichttp"
)

type DirectoryListing struct {
	externalapp.DirectoryEntry
	Host     string  `json:"host"`
	Verified bool    `json:"verified"`
	IconURL  *string `json:"icon_url" nullable:"true"`
}

type DirectoryData struct {
	Available bool               `json:"available"`
	Entries   []DirectoryListing `json:"entries"`
}

type DirectoryStatus struct {
	Verified, Revoked bool
	IconURL           *string
}

type directorySnapshot struct {
	sequence int64
	themes   []externalapp.DirectoryTheme
	until    time.Time
	data     DirectoryData
	status   map[string]DirectoryStatus
	icons    map[string][]byte
}

type directoryCache struct {
	url    string
	keys   map[string]ed25519.PublicKey
	client *http.Client

	mu       sync.Mutex
	loading  chan struct{}
	snapshot directorySnapshot
}

// WithDirectory configures the optional catalog at startup. Trust anchors are
// compiled in, independent of the URL operator.
func (s *Service) WithDirectory(address string) *Service {
	s.directory = &directoryCache{url: address, keys: maps.Clone(trustedDirectoryKeys), client: publichttp.NewProbe(publichttp.ProbeOptions{})}
	return s
}

func (s *Service) cachedDirectory() directorySnapshot {
	d := s.directory
	if d != nil {
		d.mu.Lock()
		defer d.mu.Unlock()
		if s.now().Before(d.snapshot.until) {
			return d.snapshot
		}
	}
	return directorySnapshot{}
}

// DirectoryStatus is cache-only, including when called by installed app views.
func (s *Service) DirectoryStatus(clientID string) DirectoryStatus {
	return s.cachedDirectory().status[clientID]
}

func (s *Service) BrowseDirectory(ctx context.Context, user uuid.UUID) (DirectoryData, error) {
	if err := requireOwner(ctx, sqlc.New(s.db), user); err != nil {
		return DirectoryData{}, err
	}
	s.refreshDirectory(ctx)
	data := s.cachedDirectory().data
	if !data.Available {
		data.Entries = []DirectoryListing{}
	}
	return data, nil
}

func (s *Service) DirectoryIcon(ctx context.Context, user uuid.UUID, digest string) ([]byte, error) {
	if err := requireOwner(ctx, sqlc.New(s.db), user); err != nil {
		return nil, err
	}
	return s.cachedDirectory().icons[digest], nil
}

// Owner browse, consent preview, list and detail may refresh. Coalesce concurrent
// requests without holding the cache lock across network or database I/O.
func (s *Service) refreshDirectory(ctx context.Context) {
	d := s.directory
	if d == nil || d.url == "" || len(d.keys) == 0 {
		return
	}
	d.mu.Lock()
	if s.now().Before(d.snapshot.until) {
		d.mu.Unlock()
		return
	}
	if done := d.loading; done != nil {
		d.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
		}
		return
	}
	d.loading = make(chan struct{})
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		close(d.loading)
		d.loading = nil
		d.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	snap := s.loadDirectory(ctx, d)
	if !snap.data.Available {
		snap.until = s.now().Add(5 * time.Minute)
	}
	d.mu.Lock()
	d.snapshot = snap
	d.mu.Unlock()
}

func (d *directoryCache) fetch(ctx context.Context) []byte {
	u, err := url.Parse(d.url)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Fragment != "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.url, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")
	resp, err := d.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	typ, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK || err != nil || typ != "application/json" || len(resp.Header.Values("Content-Type")) != 1 {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, externalapp.MaxDirectoryBytes+1))
	if err != nil || len(raw) > externalapp.MaxDirectoryBytes {
		return nil
	}
	return raw
}

func (s *Service) loadDirectory(ctx context.Context, d *directoryCache) directorySnapshot {
	raw := d.fetch(ctx)
	if len(raw) == 0 {
		return directorySnapshot{}
	}
	q := sqlc.New(s.db)
	start := s.now()
	clock, err := q.ExternalAppClock(ctx)
	if err != nil {
		return directorySnapshot{}
	}
	doc, err := externalapp.VerifyDirectory(ctx, raw, d.keys, clock.Time)
	if err != nil {
		return directorySnapshot{}
	}
	// Convert the database expiry to a conservative process-local deadline.
	until := start.Add(min(time.Hour, doc.ExpiresAt.Sub(clock.Time)))
	if _, err = q.AcceptExternalAppDirectory(ctx, sqlc.AcceptExternalAppDirectoryParams{Candidate: doc.Sequence, Expiry: pgtype.Timestamptz{Time: doc.ExpiresAt, Valid: true}}); err != nil {
		return directorySnapshot{}
	}
	snap := directorySnapshot{sequence: doc.Sequence, themes: doc.Themes, until: until, data: DirectoryData{Available: true, Entries: make([]DirectoryListing, 0, len(doc.Entries))}, status: map[string]DirectoryStatus{}, icons: map[string][]byte{}}
	for _, e := range doc.Entries {
		status := DirectoryStatus{Verified: true}
		if len(e.PNG) > 0 {
			digest := fmt.Sprintf("%x", sha256.Sum256(e.PNG))
			path := "/api/v1/external-apps/directory/icons/" + digest
			status.IconURL = &path
			snap.icons[digest] = e.PNG
			e.PNG = nil
		}
		snap.status[e.ClientID] = status
		snap.data.Entries = append(snap.data.Entries, DirectoryListing{DirectoryEntry: e, Host: displayHost(e.ClientID), Verified: true, IconURL: status.IconURL})
	}
	for _, id := range doc.Revoked {
		snap.status[id] = DirectoryStatus{Revoked: true}
	}
	return snap
}

// ThemeDirectory shares the verified snapshot and rollback floor with apps.
// The caller checks theme permissions first. Treat the returned data as immutable.
func (s *Service) ThemeDirectory(ctx context.Context) (int64, []externalapp.DirectoryTheme, bool) {
	s.refreshDirectory(ctx)
	snap := s.cachedDirectory()
	return snap.sequence, snap.themes, snap.data.Available
}
