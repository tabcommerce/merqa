package assetstore

import (
	"container/list"
	"sync"
)

// DefaultThemeObjectCacheBytes caps the verified theme bodies one process keeps.
const DefaultThemeObjectCacheBytes = 64 << 20

// objectCache keeps verified, immutable theme object bodies by generation key,
// least recently used first out, bounded by total bytes.
type objectCache struct {
	mu    sync.Mutex
	limit int64
	used  int64
	order *list.List
	items map[string]*list.Element
}

type cachedObject struct {
	key  string
	body []byte
}

func newObjectCache(limit int64) *objectCache {
	return &objectCache{limit: limit, order: list.New(), items: map[string]*list.Element{}}
}

func (c *objectCache) get(key string) ([]byte, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(e)
	return append([]byte(nil), e.Value.(*cachedObject).body...), true
}

func (c *objectCache) put(key string, body []byte) {
	if c == nil || int64(len(body)) > c.limit {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[key]; ok {
		c.order.MoveToFront(e)
		return
	}
	c.items[key] = c.order.PushFront(&cachedObject{key: key, body: append([]byte(nil), body...)})
	c.used += int64(len(body))
	for c.used > c.limit {
		c.removeElement(c.order.Back())
	}
}

func (c *objectCache) remove(key string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[key]; ok {
		c.removeElement(e)
	}
}

func (c *objectCache) removeElement(e *list.Element) {
	item := c.order.Remove(e).(*cachedObject)
	delete(c.items, item.key)
	c.used -= int64(len(item.body))
}

func (c *objectCache) bytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.used
}
