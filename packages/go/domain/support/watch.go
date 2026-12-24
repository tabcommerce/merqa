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
	cancel context.CancelFunc
}

func (s *Service) Watch(ctx context.Context, id uuid.UUID) (<-chan struct{}, func(), error) {
	w := &s.watchers
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.count >= 2048 || len(w.peers[id]) >= 64 {
		return nil, nil, ErrBusy
	}
	if w.count == 0 {
		dial, done := context.WithTimeout(ctx, 2*time.Second)
		defer done()
		// Acquire through the store pool so admission and ownership hooks run.
		pooled, err := s.db.Acquire(dial)
		if err != nil {
			return nil, nil, err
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
			return nil, nil, err
		}
		var run context.Context
		run, w.cancel = context.WithCancel(context.Background())
		w.peers = make(map[uuid.UUID]map[chan struct{}]bool)
		go func() { defer release(); w.listen(run, conn) }()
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
		if w.count == 0 {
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
			w.peers = nil
			w.count = 0
			w.cancel()
			w.mu.Unlock()
			return
		}
		if id, e := uuid.Parse(n.Payload); e == nil && id != uuid.Nil {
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
