// Package membudget accounts for burst allocations across one store's runtime.
package membudget

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

var (
	ErrBusy = errors.New("store memory busy, retry shortly")
	ErrSize = errors.New("operation exceeds store memory capacity")
	store   atomic.Pointer[Budget]
)

// Install is called before starting the store's HTTP and job dispatchers.
func Install(b *Budget) { store.Store(b) }
func Store() *Budget    { return store.Load() }

type Priority int

const (
	Customer Priority = iota
	Background
)

type backgroundKey struct{}

func WithBackground(ctx context.Context) context.Context {
	return context.WithValue(ctx, backgroundKey{}, true)
}
func RenderPriority(ctx context.Context) Priority {
	if ctx.Value(backgroundKey{}) != nil {
		return Background
	}
	return Customer
}

type ticket struct {
	passes   int
	size     int64
	priority Priority
	ready    chan struct{}
}
type Budget struct {
	mu             sync.Mutex
	capacity, used int64
	borrowRaster   bool
	limit          int
	receiving      chan struct{}
	wait           []*ticket
	// DropIdle synchronously reaps cached processes before a large allocation.
	// Set once during bootstrap.
	DropIdle func()
}

// DefaultMemory is the store's assumed host memory when it cannot be measured.
// All pools must size their requests against the same fallback.
const DefaultMemory = 512 << 20

// Keep space for the main runtime, payment boundary, executable pages and
// request buffers. Even on smaller machines allow one 64 MiB render.
func New(memory int64, queue int) *Budget {
	if memory <= 0 {
		memory = DefaultMemory
	}
	return &Budget{
		capacity: max(64<<20, memory-max(144<<20, memory/3)),
		// A 256 MiB VM can expose only 208 MiB after kernel reservations.
		// Check visible memory directly: the 64 MiB render floor also applies
		// to 128 MiB machines, where a full-size photo would not fit.
		borrowRaster: memory >= 208<<20,
		limit:        queue,
		receiving:    make(chan struct{}, min(64, max(4, memory/(32<<20)))),
	}
}

// Acquire grants in priority order, FIFO within a class. A caller never
// holds a partial reservation. A nil budget means no composed server.
func (b *Budget) Acquire(ctx context.Context, size int64, p Priority, timeout time.Duration) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b == nil {
		return func() {}, nil
	}
	if size <= 0 || size > b.capacity {
		return nil, ErrSize
	}
	t := &ticket{size: size, priority: p, ready: make(chan struct{})}
	b.mu.Lock()
	if len(b.wait) >= b.limit {
		b.mu.Unlock()
		return nil, ErrBusy
	}
	i := len(b.wait)
	// Every queued background operation can be overtaken by at most
	// eight new customers. Then let enough bytes drain for the entire grant.
	for i > 0 && b.wait[i-1].priority > p && b.wait[i-1].passes < 8 {
		b.wait[i-1].passes++
		i--
	}
	b.wait = slices.Insert(b.wait, i, t)
	b.dispatch()
	b.mu.Unlock()

	release := sync.OnceFunc(func() { b.mu.Lock(); b.used -= size; b.dispatch(); b.mu.Unlock() })
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-t.ready:
		if err := ctx.Err(); err != nil {
			release()
			return nil, err
		}
		return release, nil
	case <-ctx.Done():
	case <-timer.C:
	}
	b.mu.Lock()
	if i := slices.Index(b.wait, t); i >= 0 {
		b.wait = slices.Delete(b.wait, i, i+1)
	} else {
		// Cancellation raced with dispatch. Return the grant while still locked.
		b.used -= size
	}
	b.dispatch()
	b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, ErrBusy
}

func (b *Budget) dispatch() {
	for len(b.wait) > 0 {
		t := b.wait[0]
		if b.used+t.size > b.capacity {
			return
		}
		b.wait = slices.Delete(b.wait, 0, 1)
		b.used += t.size
		close(t.ready)
	}
}

// Receive limits simultaneous multipart parsers, independent of raster work.
// A full queue is rejected before reading the first byte.
func (b *Budget) Receive() (func(), error) {
	if b == nil {
		return func() {}, nil
	}
	select {
	case b.receiving <- struct{}{}:
		return sync.OnceFunc(func() { <-b.receiving }), nil
	default:
		return nil, ErrBusy
	}
}

// RasterCost lets a single large decoder borrow unused runtime headroom
// after idle workers have exited. Smaller containers lack that headroom.
func (b *Budget) RasterCost(bytes int64) int64 {
	if b != nil && b.borrowRaster {
		return min(bytes, b.capacity)
	}
	return bytes
}
