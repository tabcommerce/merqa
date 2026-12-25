package support

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// One LISTEN connection per active service. A signal is only a hint to
// re-read with the caller's credential. Slow subscribers coalesce changes.
type watchers struct {
	mu     sync.Mutex
	peers  map[uuid.UUID]map[chan struct{}]bool
	count  int
	access *availabilityGroup
	cancel context.CancelFunc
}

func (s *Service) Watch(ctx context.Context, id uuid.UUID) (<-chan struct{}, func(), error) {
	w := &s.watchers
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.count >= 2048 || len(w.peers[id]) >= 64 {
		return nil, nil, ErrBusy
	}
	if err := s.startListener(ctx); err != nil {
		return nil, nil, err
	}
	ch := make(chan struct{}, 1)
	if w.peers[id] == nil {
		w.peers[id] = make(map[chan struct{}]bool)
	}
	w.peers[id][ch] = true
	w.count++
	return ch, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if !w.peers[id][ch] {
			return
		}
		delete(w.peers[id], ch)
		if len(w.peers[id]) == 0 {
			delete(w.peers, id)
		}
		w.count--
		if w.count == 0 && w.access == nil {
			w.cancel()
		}
	}, nil
}

func (w *watchers) listen(ctx context.Context, conn *pgx.Conn) {
	defer conn.Close(context.Background())
	for {
		n, err := conn.WaitForNotification(ctx)
		w.mu.Lock()
		if ctx.Err() != nil {
			w.mu.Unlock()
			return
		}
		if err != nil {
			for _, group := range w.peers {
				for ch := range group {
					close(ch)
				}
			}
			w.invalidateAccess()
			w.access = nil
			w.peers = nil
			w.count = 0
			w.cancel()
			w.mu.Unlock()
			return
		}
		if n.Payload == "availability" {
			w.invalidateAccess()
		} else if id, e := uuid.Parse(n.Payload); e == nil && id != uuid.Nil {
			for _, key := range []uuid.UUID{id, uuid.Nil} {
				for ch := range w.peers[key] {
					select {
					case ch <- struct{}{}:
					default:
					}
				}
			}
		}
		w.mu.Unlock()
	}
}

// Called with the watchers lock. LISTEN must be active before the first read.
func (s *Service) startListener(ctx context.Context) error {
	w := &s.watchers
	if w.count == 0 && w.access == nil {
		dial, done := context.WithTimeout(ctx, 2*time.Second)
		defer done()
		// Acquire through the store pool so admission and ownership hooks run.
		pooled, err := s.db.Acquire(dial)
		if err != nil {
			return err
		}
		conn := pooled.Conn()
		release := pooled.Release
		if s.db.Config().MaxConns == 1 {
			// A single-slot pool must remain able to service the reconciliatory read.
			conn = pooled.Hijack()
			release = func() {}
		}
		if _, err = conn.Exec(dial, "LISTEN merqa_support"); err != nil {
			conn.Close(context.Background())
			release()
			return err
		}
		var run context.Context
		run, w.cancel = context.WithCancel(context.Background())
		w.peers = make(map[uuid.UUID]map[chan struct{}]bool)
		go func() { defer release(); w.listen(run, conn) }()
	}
	return nil
}

// Availability is identical for all anonymous visitors to this store. Share
// the read and broadcast channel until the next committed settings change.
type availabilityGroup struct {
	refs    int
	changed chan struct{}
	read    func() (bool, error)
}

func (w *watchers) invalidateAccess() {
	if a := w.access; a != nil && a.changed != nil {
		close(a.changed)
		a.changed = nil
		a.read = nil
	}
}

// WatchAvailability returns a snapshot reader and a release function. Call
// the reader again when its channel closes. Listener failure ends the group.
func (s *Service) WatchAvailability(ctx context.Context) (snapshot func() (bool, <-chan struct{}, error), stop func(), err error) {
	w := &s.watchers
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.access != nil && w.access.refs >= 8192 {
		return nil, nil, ErrBusy
	}
	if err := s.startListener(ctx); err != nil {
		return nil, nil, err
	}
	if w.access == nil {
		w.access = &availabilityGroup{}
	}
	a := w.access
	a.refs++
	snapshot = func() (bool, <-chan struct{}, error) {
		w.mu.Lock()
		if a != w.access {
			w.mu.Unlock()
			return false, nil, ErrBusy
		}
		if a.changed == nil {
			a.changed = make(chan struct{})
			a.read = sync.OnceValues(func() (bool, error) {
				// No individual visitor owns the shared read.
				c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				return s.Enabled(c)
			})
		}
		read, changed := a.read, a.changed
		w.mu.Unlock()
		enabled, e := read()
		if e != nil {
			w.mu.Lock()
			if a == w.access && a.changed == changed {
				w.invalidateAccess()
			}
			w.mu.Unlock()
		}
		return enabled, changed, e
	}
	stop = sync.OnceFunc(func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		a.refs--
		if a == w.access && a.refs == 0 {
			w.access = nil
			if w.count == 0 {
				w.cancel()
			}
		}
	})
	return snapshot, stop, nil
}
