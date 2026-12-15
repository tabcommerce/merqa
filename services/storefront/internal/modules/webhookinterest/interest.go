package webhookinterest

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/platformevents"

	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

const (
	// CacheTTL bounds how long a store's subscribers are reused (platform-events.md).
	CacheTTL = 30 * time.Second
	// maxStores bounds the cache; past it, expired entries are dropped first, then everything.
	maxStores = 10000
)

type Interest struct {
	DB     *pgxpool.Pool
	Now    func() time.Time
	mu     sync.Mutex
	stores map[uuid.UUID]snapshot
}

type snapshot struct {
	at          time.Time
	subscribers [][]string
}

// Interested says whether the event has a subscriber in its store.
func (i *Interest) Interested(ctx context.Context, e platformevents.Event) (bool, error) {
	s, err := i.snapshot(ctx, e.StoreID)
	if err != nil {
		return false, err
	}
	for _, c := range s.subscribers {
		if e.Type == "catalog.sync_required" || slices.Contains(c, e.Type) {
			return true, nil
		}
	}
	return false, nil
}

func (i *Interest) now() time.Time {
	if i.Now == nil {
		return time.Now()
	}
	return i.Now()
}

func (i *Interest) snapshot(ctx context.Context, store uuid.UUID) (snapshot, error) {
	now := i.now()
	i.mu.Lock()
	cached, ok := i.stores[store]
	i.mu.Unlock()
	if ok && now.Sub(cached.at) < CacheTTL && !now.Before(cached.at) {
		return cached, nil
	}
	s, err := i.load(ctx, store)
	if err != nil {
		return snapshot{}, err
	}
	s.at = now
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.stores == nil {
		i.stores = map[uuid.UUID]snapshot{}
	}
	if len(i.stores) >= maxStores {
		for id, old := range i.stores {
			if now.Sub(old.at) >= CacheTTL {
				delete(i.stores, id)
			}
		}
		if len(i.stores) >= maxStores {
			clear(i.stores)
		}
	}
	i.stores[store] = s
	return s, nil
}

// load reads a store's possible subscribers.
func (i *Interest) load(ctx context.Context, store uuid.UUID) (snapshot, error) {
	applications, err := sqlc.New(i.DB).AppEventApplications(ctx)
	if err != nil {
		return snapshot{}, err
	}
	out := snapshot{subscribers: make([][]string, 0, len(applications))}
	for _, row := range applications {
		out.subscribers = append(out.subscribers, row.Topics)
	}
	return out, nil
}
