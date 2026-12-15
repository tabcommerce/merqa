package storefront

import (
	"context"
	"crypto/sha256"
	"sync"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/storefront/internal/storeapi"
)

const (
	subscriberLookupTTL        = 10 * time.Minute
	subscriberLookupTimeout    = 750 * time.Millisecond
	subscriberFailureBackoff   = time.Minute
	subscriberLookupsPerMinute = 30
	maxSubscriberEntries       = 8192
	maxSubscriberBudgets       = 2048
)

type subscriberKey struct {
	store  uuid.UUID
	digest [sha256.Size]byte
}

func subscriberKeyFor(store uuid.UUID, session, cart string) subscriberKey {
	// The customer session comes first. A customer session and cart with identical bytes are distinct credentials.
	if session != "" {
		return subscriberKey{store, sha256.Sum256([]byte("customer\x00" + session))}
	}
	return subscriberKey{store, sha256.Sum256([]byte("cart\x00" + cart))}
}

type subscriberEntry struct {
	shopper     storeapi.MarketingShopper
	expires     time.Time
	pending     chan struct{}
	invalidated bool
}

// Each slot can admit one origin read per rolling minute.
type subscriberBudget struct {
	starts [subscriberLookupsPerMinute]time.Time
	next   int
	last   time.Time
}

type subscriberCache struct {
	mu        sync.Mutex
	now       func() time.Time
	entries   map[subscriberKey]*subscriberEntry
	budgets   map[uuid.UUID]*subscriberBudget
	nextSweep time.Time
}

func newSubscriberCache(now func() time.Time) *subscriberCache {
	return &subscriberCache{now: now, entries: make(map[subscriberKey]*subscriberEntry), budgets: make(map[uuid.UUID]*subscriberBudget)}
}

// Called under the mutex. Never evict a live answer or an active store budget to admit a miss.
func (c *subscriberCache) sweep(now time.Time) {
	if now.Before(c.nextSweep) {
		return
	}
	c.nextSweep = now.Add(time.Minute)
	for key, e := range c.entries {
		if e.pending == nil && !now.Before(e.expires) {
			delete(c.entries, key)
		}
	}
	for store, b := range c.budgets {
		if now.Sub(b.last) >= time.Minute {
			delete(c.budgets, store)
		}
	}
}

func (c *subscriberCache) admit(store uuid.UUID, now time.Time) bool {
	b := c.budgets[store]
	if b == nil {
		if len(c.budgets) >= maxSubscriberBudgets {
			return false
		}
		b = &subscriberBudget{}
		c.budgets[store] = b
	}
	if now.Sub(b.starts[b.next]) < time.Minute {
		return false
	}
	b.starts[b.next] = now
	b.next = (b.next + 1) % len(b.starts)
	b.last = now
	return true
}

func (c *subscriberCache) resolve(ctx context.Context, key subscriberKey, load func(context.Context) (storeapi.MarketingShopper, error)) storeapi.MarketingShopper {
	var unknown storeapi.MarketingShopper
	c.mu.Lock()
	now := c.now()
	c.sweep(now)
	if e := c.entries[key]; e != nil {
		if pending := e.pending; pending != nil {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return unknown
			case <-pending:
				return e.shopper
			}
		}
		if now.Before(e.expires) {
			shopper := e.shopper
			c.mu.Unlock()
			return shopper
		}
		delete(c.entries, key)
	}
	if len(c.entries) >= maxSubscriberEntries || !c.admit(key.store, now) {
		c.mu.Unlock()
		return unknown
	}
	e := &subscriberEntry{pending: make(chan struct{})}
	c.entries[key] = e
	c.mu.Unlock()

	lookup, cancel := context.WithTimeout(ctx, subscriberLookupTimeout)
	defer cancel()
	shopper, err := load(lookup)
	ttl := subscriberLookupTTL
	if err != nil || lookup.Err() != nil {
		shopper = unknown
		ttl = subscriberFailureBackoff
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if e.invalidated {
		delete(c.entries, key)
		shopper = unknown
	}
	e.shopper = shopper
	e.expires = c.now().Add(ttl)
	close(e.pending)
	e.pending = nil
	return shopper
}

func (c *subscriberCache) forget(key subscriberKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entries[key]; e != nil && e.pending != nil {
		e.invalidated = true
		return
	}
	delete(c.entries, key)
}
