// Package bytecache is an in-process LRU bounded by bytes rather than entry
// count, with an optional TTL.
package bytecache

import (
	"container/list"
	"sync"
	"time"
)

type Options struct {
	// MaxBytes bounds the sum of entry sizes. Required.
	MaxBytes int64
	// TTL expires entries; zero keeps them until evicted.
	TTL time.Duration
	Now func() time.Time
}

type entry[K comparable, V any] struct {
	key     K
	value   V
	size    int64
	expires time.Time
}

type Cache[K comparable, V any] struct {
	opts  Options
	mu    sync.Mutex
	order *list.List // front: most recently used
	items map[K]*list.Element
	bytes int64
}

func New[K comparable, V any](opts Options) *Cache[K, V] {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Cache[K, V]{opts: opts, order: list.New(), items: map[K]*list.Element{}}
}

// Get returns a live entry and marks it recently used.
func (c *Cache[K, V]) Get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var zero V
	el, ok := c.items[key]
	if !ok {
		return zero, false
	}
	e := el.Value.(*entry[K, V])
	if !e.expires.IsZero() && !c.opts.Now().Before(e.expires) {
		c.remove(el)
		return zero, false
	}
	c.order.MoveToFront(el)
	return e.value, true
}

// Add stores value with its size in bytes and reports whether it was kept.
// An entry larger than the cache is refused.
func (c *Cache[K, V]) Add(key K, value V, size int64) bool {
	if size < 0 {
		size = 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.remove(el)
	}
	if size > c.opts.MaxBytes {
		return false
	}
	for size > c.opts.MaxBytes-c.bytes {
		c.remove(c.order.Back())
	}
	e := &entry[K, V]{key: key, value: value, size: size}
	if c.opts.TTL > 0 {
		e.expires = c.opts.Now().Add(c.opts.TTL)
	}
	c.items[key] = c.order.PushFront(e)
	c.bytes += size
	return true
}

func (c *Cache[K, V]) remove(el *list.Element) {
	e := c.order.Remove(el).(*entry[K, V])
	delete(c.items, e.key)
	c.bytes -= e.size
}

// Bytes is the sum of the sizes held.
func (c *Cache[K, V]) Bytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bytes
}
