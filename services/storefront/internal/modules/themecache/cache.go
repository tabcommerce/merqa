// Package themecache keeps themes in process memory (architecture §4.5).
// The live theme id and version are refreshed on demand from PostgreSQL; a theme
// version is loaded once (manifest + missing blobs) and then rendered
// without touching the database. Blob bodies are shared across versions by
// hash.
//
// ponytail: themes live only in memory; a new instance cannot load themes
// while PostgreSQL is down. Upgrade path: spill blobs to local disk by
// sha256 (immutable, no consistency issue).
package themecache

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/singleflight"

	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/bytecache"
	"tabcommerce.io/platform/wake"
	"tabcommerce.io/storefront/internal/modules/lastgood"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/themeproto"
)

var ErrNoLiveTheme = errors.New("the store has no live theme")

type Deps struct {
	ContentObjects *assetstore.ThemeObjects
	DB             *pgxpool.Pool
	Logger         *slog.Logger
	// AssetsBaseURL prefixes asset URLs: <base>/<sha256>/<filename>.
	AssetsBaseURL string
	PollInterval  time.Duration
	// Outage is shared with the other reads of DB; nil gives this cache its own.
	Outage *lastgood.Outage
}

// Cache bounds: loaded theme versions (each holds its file map) and shared
// blob bodies.
const (
	maxThemes = 2000
	// maxBlobBytes bounds shared document bodies by size (SF2-16): bodies
	// are content-addressed and shared across versions.
	maxBlobBytes = 256 << 20
	// Each canonical object read gets its own deadline; a cold load of a
	// whole theme gets loadTimeout.
	objectTimeout = 10 * time.Second
	loadTimeout   = 60 * time.Second
)

type Cache struct {
	deps   Deps
	themes *lru.Cache[themeKey, *Theme]
	blobs  *bytecache.Cache[[32]byte, []byte]
	loads  singleflight.Group

	mu              sync.Mutex
	checkedUntil    time.Time
	checkedRevision uint64
	live            liveTheme
	// current is what Current last read per store, for while PostgreSQL
	// cannot be reached (package lastgood).
	current *lastgood.Memory[uuid.UUID, liveTheme]
}

type themeKey struct {
	id      uuid.UUID
	version int64
}

type liveTheme struct {
	id      uuid.UUID
	version int64
}

func New(deps Deps) *Cache {
	themes, _ := lru.New[themeKey, *Theme](maxThemes)
	blobs := bytecache.New[[32]byte, []byte](bytecache.Options{MaxBytes: maxBlobBytes})
	if deps.Outage == nil {
		deps.Outage = &lastgood.Outage{}
	}
	return &Cache{deps: deps, themes: themes, blobs: blobs, current: lastgood.New[uuid.UUID, liveTheme](deps.Outage, "live theme", maxThemes)}
}

// Theme is one immutable theme version, ready to render. It implements
// themeproto.Reader.
type Theme struct {
	StoreID uuid.UUID
	ID      uuid.UUID
	Version int64
	files   map[string][]byte // documents
	assets  map[string]string // asset path → hex sha256
	base    string
	// A version's files never change, so what page views derive from the files alone is kept
	// here for as long as the version stays in the cache (themeproto.Memoizer).
	themeproto.MemoStore
}

var _ themeproto.Reader = (*Theme)(nil)
var _ themeproto.Memoizer = (*Theme)(nil)

func (t *Theme) AssetURL(_ context.Context, p string) string {
	p = strings.TrimPrefix(p, "/")
	if sum, ok := t.assets["assets/"+p]; ok {
		return t.base + "/" + sum + "/" + path.Base(p)
	}
	// Unknown asset: an obviously broken URL, visible in the page, rather
	// than a guess.
	return t.base + "/missing/" + path.Base(p)
}

func (t *Theme) ScriptPaths() []string {
	var paths []string
	for p, sum := range t.assets {
		if strings.HasSuffix(strings.ToLower(p), ".js") {
			paths = append(paths, "/assets/"+sum+"/"+path.Base(p))
		}
	}
	return paths
}

func (t *Theme) FileURL(ctx context.Context, p string) string { return t.AssetURL(ctx, p) }

func (t *Theme) GetIcon(ctx context.Context, name string) (string, error) {
	body, err := t.GetThemeFile(ctx, "snippets/icon-"+name+".liquid")
	if err != nil {
		return "", themeproto.ErrIconNotFound
	}
	return string(body), nil
}

func (t *Theme) ThemeFileExists(_ context.Context, p string) (bool, error) {
	_, doc := t.files[p]
	_, asset := t.assets[p]
	return doc || asset, nil
}

func (t *Theme) GetThemeFile(ctx context.Context, p string) ([]byte, error) {
	if body, ok := t.files[p]; ok {
		return body, nil
	}
	return nil, themeproto.ErrThemeFileNotFound
}

func (t *Theme) ListFiles(_ context.Context, prefix string) ([]string, error) {
	prefix = strings.TrimSuffix(prefix, "/") + "/"
	var out []string
	for p := range t.assets {
		if strings.HasPrefix(p, prefix) && !strings.Contains(strings.TrimPrefix(p, prefix), "/") {
			out = append(out, p)
		}
	}
	for p := range t.files {
		if strings.HasPrefix(p, prefix) && !strings.Contains(strings.TrimPrefix(p, prefix), "/") {
			out = append(out, p)
		}
	}
	return out, nil
}

// Live returns the store's live theme at its current version.
func (c *Cache) Live(ctx context.Context, storeID uuid.UUID) (*Theme, error) {
	live, err := c.readLive(ctx, false)
	if err != nil {
		return nil, err
	}
	return c.Load(ctx, storeID, live.id, live.version)
}

func (c *Cache) readLive(ctx context.Context, force bool) (liveTheme, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	revision := wake.StoreRevision()
	if force || revision != c.checkedRevision || !time.Now().Before(c.checkedUntil) {
		row, err := sqlc.New(c.deps.DB).GetMainTheme(ctx)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			if force || c.live.id == uuid.Nil {
				return liveTheme{}, err
			}
		} else {
			c.live = liveTheme{id: row.ID, version: row.Version}
		}
		interval := c.deps.PollInterval
		if interval <= 0 {
			interval = 5 * time.Second
		}
		c.checkedUntil = time.Now().Add(interval)
		c.checkedRevision = revision
	}
	if c.live.id == uuid.Nil {
		return liveTheme{}, ErrNoLiveTheme
	}
	return c.live, nil
}

// Load returns one theme version, loading it once across concurrent requests.
func (c *Cache) Load(ctx context.Context, storeID, themeID uuid.UUID, version int64) (*Theme, error) {
	key := themeKey{id: themeID, version: version}
	if t, ok := c.themes.Get(key); ok && t.StoreID == storeID {
		return t, nil
	}
	ch := c.loads.DoChan(fmt.Sprintf("%s/%d", themeID, version), func() (any, error) {
		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadTimeout)
		defer cancel()
		return c.load(flightCtx, storeID, themeID, version)
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		t := res.Val.(*Theme)
		if t.StoreID != storeID {
			return nil, ErrNoLiveTheme
		}
		return t, nil
	}
}

func (c *Cache) load(ctx context.Context, storeID, themeID uuid.UUID, version int64) (*Theme, error) {
	q := sqlc.New(c.deps.DB)
	files, err := q.ListVersionThemeFiles(ctx, sqlc.ListVersionThemeFilesParams{ThemeID: themeID, ThemeVersion: version})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, ErrNoLiveTheme
	}
	t := &Theme{StoreID: storeID, ID: themeID, Version: version, files: map[string][]byte{}, assets: map[string]string{}, base: strings.TrimRight(c.deps.AssetsBaseURL, "/")}
	var missing [][]byte
	need := map[[32]byte][]string{}
	for _, f := range files {
		if kind, e := themedev.Classify(f.Path); e == nil && kind == themedev.Development {
			continue
		}
		if themeproto.IsAsset(f.Path) {
			t.assets[f.Path] = hex.EncodeToString(f.Sha256)
			continue
		}
		var sum [32]byte
		copy(sum[:], f.Sha256)
		if body, ok := c.blobs.Get(sum); ok {
			t.files[f.Path] = body
			continue
		}
		if _, seen := need[sum]; !seen {
			missing = append(missing, f.Sha256)
		}
		need[sum] = append(need[sum], f.Path)
	}
	if len(missing) > 0 {
		bodies, err := c.loadBodies(ctx, q, missing)
		if err != nil {
			return nil, err
		}
		for sum, body := range bodies {
			for _, p := range need[sum] {
				t.files[p] = body
			}
			delete(need, sum)
		}
		if len(need) > 0 {
			return nil, fmt.Errorf("theme %s: %d blob(s) missing", themeID, len(need))
		}
	}
	// Immutable manifests keep old preview pins and cold cache loads stable.
	c.themes.Add(themeKey{id: themeID, version: version}, t)
	return t, nil
}

// Watch joins the service lifetime. Version checks are driven by Live calls.
func (c *Cache) Watch(ctx context.Context) { <-ctx.Done() }

// Refresh forces a version check for admin tooling.
func (c *Cache) Refresh(ctx context.Context, storeID uuid.UUID) error {
	_, err := c.readLive(ctx, true)
	return err
}

// Current reads the authoritative main for an edge cache refill; unrelated
// delayed notifications cannot change the selected immutable theme snapshot.
func (c *Cache) Current(ctx context.Context, storeID uuid.UUID) (*Theme, error) {
	// The pointer is all a loaded theme still needs from the database: a
	// version already in memory renders through an outage.
	main, err := c.current.Read(ctx, storeID, func(ctx context.Context) (liveTheme, error) {
		row, err := sqlc.New(c.deps.DB).GetMainTheme(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return liveTheme{}, ErrNoLiveTheme
		}
		return liveTheme{id: row.ID, version: row.Version}, err
	})
	if err != nil {
		return nil, err
	}
	return c.Load(ctx, storeID, main.id, main.version)
}
