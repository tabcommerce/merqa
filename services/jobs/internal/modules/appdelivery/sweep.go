package appdelivery

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// A sweep's fairness (docs/plan/2026-11-27-app-event-delivery-fairness.md): deliveries are claimed in
// turns over (store, target) pairs in key order, PerPair at most per pair per turn, so one store's
// backlog or one app's dead endpoint holds the others back by at most PerPair sends a turn; and one
// endpoint host that stops answering is left for the rest of the sweep after its first silent send
// (docs/plan/2026-11-27-app-endpoint-limit-quarantine-replay.md).
const (
	PerPair = 2
	// Budget: a sweep claims no new batch after this long. It is below the first retry's wait and the
	// lease, so nothing a sweep claimed can come due again within it.
	Budget = 45 * time.Second
)

// Batch is how many deliveries one claim takes: two sends per worker, so a batch whose every endpoint
// hangs still ends well inside its Lease.
func Batch(concurrency int) int { return 2 * concurrency }

// Pair is a delivery's queue: its store and target (the app of an installed app, the custom application).
type Pair struct{ Store, Target uuid.UUID }

func (p Pair) after(o Pair) bool {
	if c := bytes.Compare(p.Store[:], o.Store[:]); c != 0 {
		return c > 0
	}
	return bytes.Compare(p.Target[:], o.Target[:]) > 0
}

// Cursor is the last pair served, kept across a process's sweeps so a sweep whose budget ends before
// its turn does continues where it stopped. The zero value starts at the first pair.
type Cursor struct {
	mu sync.Mutex
	at Pair
}

func (c *Cursor) get() Pair {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *Cursor) set(p Pair) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = p
}

// Queue is one kind of delivery a sweep works: installed apps' or custom applications'.
type Queue[T any] struct {
	// Claim takes up to limit due deliveries of the pairs after the cursor (PerPair each, in key order,
	// oldest first within a pair), none of the targets in skip, and counts their attempt.
	Claim func(ctx context.Context, after Pair, limit int32, skip []uuid.UUID) ([]T, error)
	Pair  func(T) Pair
	// Host is the endpoint host a delivery goes to (HostOf), or "" when it sends nothing.
	Host func(T) string
	// Work sends (or cancels) a claimed delivery and records the outcome (Save keeps a deadline from
	// discarding it).
	Work func(context.Context, T) (Outcome, error)
	// Release gives claimed deliveries that are not sent back as they were, without the attempt (Release).
	Release func(context.Context, []T) error
}

// Sweep claims and works batches until nothing is due, the budget is spent or ctx ends. Each batch is
// worked with bounded concurrency and finishes before the next is claimed. A claim that finds nothing
// after the cursor starts the next turn at the first pair.
//
// One endpoint host costs a sweep at most one send sub-timeout, however many pairs it serves (an app
// installed in many stores is a pair per store): once a send to the host ends without an answer, the
// sweep sends nothing more there. Its deliveries in the batch that have not started are given back
// untouched and its targets are left out of later claims, so no attempt is counted for the skip and the
// next sweep tries the host again. Holding back a whole target keeps a pair's order: a delivery starts
// only after the older ones of its pair in the batch (claims come oldest first), and once one of them
// is held back, so are the rest. Errors are returned once the sweep ends.
func Sweep[T any](ctx context.Context, budget time.Duration, concurrency int, cursor *Cursor, kind Queue[T]) error {
	var (
		mu       sync.Mutex
		firstErr error
		// silent are the hosts that did not answer in this sweep (written by the workers).
		silent = map[string]bool{}
	)
	note := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if firstErr == nil && err != nil {
			firstErr = err
		}
	}
	// held are the targets whose deliveries this sweep holds back; only this goroutine reads or writes it.
	held := map[uuid.UUID]bool{}
	start := time.Now()
	for ctx.Err() == nil && time.Since(start) < budget {
		after := cursor.get()
		skip := make([]uuid.UUID, 0, len(held))
		for target := range held {
			skip = append(skip, target)
		}
		claimed, err := kind.Claim(ctx, after, int32(Batch(concurrency)), skip)
		if err != nil {
			mu.Lock()
			defer mu.Unlock()
			return errors.Join(firstErr, err)
		}
		if len(claimed) == 0 {
			if after == (Pair{}) {
				break // nothing is due
			}
			cursor.set(Pair{})
			continue
		}
		last := after
		for _, d := range claimed {
			if p := kind.Pair(d); p.after(last) {
				last = p
			}
		}
		cursor.set(last)
		slots := make(chan struct{}, concurrency)
		var batch sync.WaitGroup
		// back are the claimed deliveries not sent, given back together once the batch ends.
		var back []T
		for _, d := range claimed {
			// Decided once a worker is free, so every send that ended before has been heard.
			slots <- struct{}{}
			target, host := kind.Pair(d).Target, kind.Host(d)
			mu.Lock()
			hold := held[target] || (host != "" && silent[host])
			mu.Unlock()
			if hold || ctx.Err() != nil {
				held[target] = hold || held[target]
				back = append(back, d)
				<-slots
				continue
			}
			// One send and the record of its outcome, per delivery: outcomes arrive at different times.
			batch.Go(func() {
				defer func() { <-slots }()
				o, err := kind.Work(ctx, d)
				note(err)
				if o.TimedOut && host != "" {
					mu.Lock()
					silent[host] = true
					mu.Unlock()
				}
			})
		}
		batch.Wait()
		if len(back) > 0 {
			note(kind.Release(ctx, back))
		}
	}
	mu.Lock()
	defer mu.Unlock()
	return firstErr
}

// HostOf is the host (with any port) a delivery URL names, in lower case; "" when it cannot be read.
func HostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}
