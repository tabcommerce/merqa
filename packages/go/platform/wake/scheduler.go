// Package wake runs durable work at startup, after a commit hint, or when due.
package wake

import (
	"context"
	"errors"
	"sync"
	"time"
)

const SafetyInterval = 15 * time.Minute

type task struct {
	work   bool
	turn   func(context.Context) (time.Time, error)
	signal chan struct{}
	slot   int
}

type Scheduler struct {
	mu       sync.Mutex
	tasks    map[string]*task
	started  bool
	interval time.Duration
}

func New(interval time.Duration) *Scheduler {
	if interval <= 0 || interval > SafetyInterval {
		interval = SafetyInterval
	}
	return &Scheduler{tasks: make(map[string]*task), interval: interval}
}

func (s *Scheduler) Register(name string, turn func(context.Context) (time.Time, error)) error {
	return s.register(name, turn, false)
}

// RegisterWork marks a reader of committed outbox or queue work.
func (s *Scheduler) RegisterWork(name string, turn func(context.Context) (time.Time, error)) error {
	return s.register(name, turn, true)
}

func (s *Scheduler) register(name string, turn func(context.Context) (time.Time, error), work bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if name == "" || turn == nil || s.started || s.tasks[name] != nil {
		return errors.New("invalid, duplicate or late wake registration")
	}
	s.tasks[name] = &task{work: work, turn: turn, signal: make(chan struct{}, 1), slot: len(s.tasks)}
	return nil
}

// Notify coalesces commits without waiting for any consumer.
func (s *Scheduler) Notify() {
	s.notify(false)
}

// NotifyWork skips unrelated maintenance when workers produce follow-up jobs.
func (s *Scheduler) NotifyWork() { s.notify(true) }

func (s *Scheduler) notify(workOnly bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tasks {
		if workOnly && !t.work {
			continue
		}
		select {
		case t.signal <- struct{}{}:
		default:
		}
	}
}

func (s *Scheduler) Run(ctx context.Context) error {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return errors.New("wake scheduler already started")
	}
	s.started = true
	start := time.Now()
	// Place safety probes close enough to reuse a warm connection, with room
	// for quick reads to finish before the next registration checks out.
	window := min(time.Duration(len(s.tasks))*250*time.Millisecond, s.interval/10)
	var wg sync.WaitGroup
	for _, t := range s.tasks {
		phase := start.Add(window * time.Duration(t.slot) / time.Duration(len(s.tasks)))
		wg.Go(func() { s.loop(ctx, t, phase, window) })
	}
	s.mu.Unlock()
	wg.Wait()
	return ctx.Err()
}
func (s *Scheduler) loop(ctx context.Context, t *task, phase time.Time, window time.Duration) {
	for ctx.Err() == nil {
		due, err := t.turn(ctx)
		delay := s.interval
		// Round only the safety deadline down onto this task's grid. Startup,
		// commit signals, earlier durable deadlines and error retries stay prompt.
		if window > 0 {
			delay -= (time.Since(phase) + delay) % window
		}
		if err != nil {
			delay = min(delay, time.Second)
		} else if !due.IsZero() {
			delay = min(delay, max(10*time.Millisecond, time.Until(due)))
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
		case <-t.signal:
		case <-timer.C:
		}
		timer.Stop()
	}
}
