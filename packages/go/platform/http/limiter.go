package platformhttp

import (
	"container/heap"
	"sync"
	"time"
)

// WindowLimiter allows Limit events per key in each fixed Window, in this
// process only. It tracks at most MaxKeys keys (default 65536). When full it
// removes expired windows first, then admits new keys by dropping the earliest
// live window. Keys whose windows start at the same time are evicted in order.
type WindowLimiter struct {
	Limit   int
	Window  time.Duration
	MaxKeys int

	mu       sync.Mutex
	buckets  map[string]*windowBucket
	oldest   windowHeap
	sequence uint64
}

type windowBucket struct {
	key      string
	start    time.Time
	count    int
	index    int // position in oldest, updated on each swap
	sequence uint64
}

type windowHeap []*windowBucket

func (h windowHeap) Len() int { return len(h) }
func (h windowHeap) Less(i, j int) bool {
	if h[i].start.Equal(h[j].start) {
		return h[i].sequence < h[j].sequence
	}
	return h[i].start.Before(h[j].start)
}
func (h windowHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index, h[j].index = i, j
}
func (h *windowHeap) Push(value any) {
	b := value.(*windowBucket)
	b.index = len(*h)
	*h = append(*h, b)
}
func (h *windowHeap) Pop() any {
	last := len(*h) - 1
	b := (*h)[last]
	(*h)[last] = nil
	*h = (*h)[:last]
	return b
}

func (l *WindowLimiter) evictOldest() {
	delete(l.buckets, heap.Pop(&l.oldest).(*windowBucket).key)
}

// Allow counts one event for key and reports whether it is within the limit.
func (l *WindowLimiter) Allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	b := l.buckets[key]
	if b != nil && now.Sub(b.start) < l.Window {
		if b.count >= l.Limit {
			return false
		}
		b.count++
		return true
	}

	if b == nil {
		limit := l.MaxKeys
		if limit <= 0 {
			limit = 1 << 16
		}
		if len(l.buckets) >= limit {
			for len(l.oldest) > 0 && now.Sub(l.oldest[0].start) >= l.Window {
				l.evictOldest()
			}
			if len(l.buckets) >= limit {
				l.evictOldest()
			}
		}
	}
	if l.Limit <= 0 {
		return false
	}
	l.sequence++
	if b != nil {
		b.start, b.count, b.sequence = now, 1, l.sequence
		heap.Fix(&l.oldest, b.index)
		return true
	}

	if l.buckets == nil {
		l.buckets = make(map[string]*windowBucket)
	}
	b = &windowBucket{key: key, start: now, count: 1, sequence: l.sequence}
	l.buckets[key] = b
	heap.Push(&l.oldest, b)
	return true
}
