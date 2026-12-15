package renderworker

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"time"
)

// A session worker stays after its request and serves later requests of the
// same scope and session key, so what it built for the first (parsed
// templates, the theme snapshot) is not built again. The limits of a
// one-request worker apply unchanged, with these differences:
//
//   - its CPU-time limit covers its whole life (sessionCPU, not requestCPU);
//   - the host ends it when a request fails or runs out of time, when it has
//     been busy for sessionBusy in total, when it holds more than
//     sessionKeepBytes after a request, or when it has waited for IdleTime;
//   - at most Config.Idle wait at once, and the pool ends waiting workers
//     first when its workers together hold more than they may (memory.go).
//
// So waiting workers hold at most Config.Idle × sessionKeepBytes.
//
// It serves one request at a time and only ever requests of one scope.
const (
	sessionFlag = "--render-worker-session"
	// requestCPU and sessionCPU are RLIMIT_CPU in seconds. A one-request
	// worker gets requestCPU, or its WallTime if that is longer. Two threads
	// (GOMAXPROCS) can use 60 s in sessionBusy plus one last request of the
	// longest WallTime (10 s), so a session worker never meets its limit in
	// service.
	requestCPU  = 3
	sessionCPU  = 90
	sessionBusy = 20 * time.Second
	// A waiting worker for the Base theme holds 15-20 MiB (measured
	// 2026-11-27); one past this is not kept. It is also what the pool plans
	// one worker to hold when it derives how many may run (self.go).
	sessionKeepBytes = 64 << 20
)

type worker struct {
	scope, key string
	pool       *Pool
	proc       *process
	in         io.WriteCloser
	out        io.ReadCloser
	busy       time.Duration
	timer      *time.Timer
}

// RunSession is Run for a request whose worker may serve later requests of
// the same scope and key. open runs once the request is admitted and returns
// the key and the request's builder. The builder is told whether its worker
// has answered an earlier request of that key, and so holds what the two
// sides keep between requests; a kept worker that fails is replaced once, and
// the builder is called again with false.
func (p *Pool) RunSession(ctx context.Context, scope string, open func() (string, func(held bool) ([]byte, error), error)) ([]byte, error) {
	release, err := p.admit(ctx, scope)
	if err != nil {
		return nil, err
	}
	defer release()
	key, build, err := open()
	if err != nil {
		return nil, err
	}
	if p.config.Idle == 0 {
		input, err := build(false)
		if err != nil {
			return nil, err
		}
		return p.once(ctx, input)
	}
	if key == "" || len(key) > 128 {
		return nil, ErrInput
	}
	bounded, cancel := context.WithTimeout(ctx, p.config.WallTime)
	defer cancel()
	if w := p.take(scope, key); w != nil {
		// A panicking builder cannot return its borrowed worker to the pool.
		borrowed := true
		defer func() {
			if borrowed {
				w.close()
			}
		}()
		input, err := p.sized(build(true))
		borrowed = false
		if err != nil {
			p.keep(w)
			return nil, err
		}
		output, err := p.serve(bounded, w, input)
		// Out of time, over the output budget or ended for the pool's memory,
		// the request is not tried again.
		if err == nil || bounded.Err() != nil || errors.Is(err, ErrOutput) || errors.Is(err, ErrMemory) {
			return output, err
		}
	}
	input, err := p.sized(build(false))
	if err != nil {
		return nil, err
	}
	p.beforeStart()
	w, err := p.start(scope, key)
	if err != nil {
		return nil, err
	}
	return p.serve(bounded, w, input)
}

func (p *Pool) sized(input []byte, err error) ([]byte, error) {
	if err == nil && len(input) > p.config.MaxInput {
		return nil, ErrInput
	}
	return input, err
}

// Close ends the waiting session workers. Requests still running finish, and
// their workers are not kept.
func (p *Pool) Close() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.DropIdle()
	p.closing.Wait()
}

// DropIdle frees resumable workers without closing the pool.
func (p *Pool) DropIdle() {
	p.mu.Lock()
	idle := p.idle
	p.idle = nil
	for _, w := range idle {
		w.timer.Stop()
	}
	p.mu.Unlock()
	for _, w := range idle {
		w.close()
	}
}

func (p *Pool) start(scope, key string) (*worker, error) {
	cmd := exec.Command(p.config.Program, p.arguments(true)...)
	cmd.Env = p.env
	// Stderr stays unset (the null device), as for a one-request worker.
	in, err := cmd.StdinPipe()
	if err == nil {
		var out io.ReadCloser
		if out, err = cmd.StdoutPipe(); err == nil {
			if err = cmd.Start(); err == nil {
				return &worker{scope: scope, key: key, pool: p, proc: p.track(cmd), in: in, out: out}, nil
			}
			out.Close()
		}
		in.Close()
	}
	return nil, fmt.Errorf("%w: %v", ErrProcess, err)
}

// serve sends one request to w. A worker that answered is kept; any other
// outcome ends it.
func (p *Pool) serve(ctx context.Context, w *worker, input []byte) ([]byte, error) {
	type answer struct {
		output []byte
		err    error
	}
	done := make(chan answer, 1)
	start := time.Now()
	go func() {
		output, err := w.exchange(input, p.config.MaxOutput)
		done <- answer{output, err}
	}()
	var got answer
	select {
	case got = <-done:
	case <-ctx.Done():
		// Ending the worker closes its pipes, which ends the exchange.
		w.close()
		<-done
		return nil, ctx.Err()
	}
	w.busy += time.Since(start)
	if got.err != nil {
		w.close()
		if w.proc.evicted.Load() {
			return nil, ErrMemory
		}
		return nil, got.err
	}
	p.keep(w)
	return got.output, nil
}

// exchange writes one length-prefixed request and reads one length-prefixed result.
func (w *worker) exchange(input []byte, max int) ([]byte, error) {
	var head [4]byte
	binary.BigEndian.PutUint32(head[:], uint32(len(input)))
	if _, err := w.in.Write(head[:]); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProcess, err)
	}
	if _, err := w.in.Write(input); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProcess, err)
	}
	if _, err := io.ReadFull(w.out, head[:]); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProcess, err)
	}
	size := binary.BigEndian.Uint32(head[:])
	if size > uint32(max) {
		return nil, ErrOutput
	}
	output := make([]byte, size)
	if _, err := io.ReadFull(w.out, output); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProcess, err)
	}
	return output, nil
}

func (w *worker) close() {
	w.in.Close()
	w.out.Close()
	_ = w.proc.cmd.Process.Kill()
	_ = w.proc.cmd.Wait()
	w.pool.untrack(w.proc)
}

func (p *Pool) take(scope, key string) *worker {
	p.mu.Lock()
	defer p.mu.Unlock()
	// The most recently used worker is the likeliest to be alive.
	for i := len(p.idle) - 1; i >= 0; i-- {
		if w := p.idle[i]; w.scope == scope && w.key == key {
			p.idle = append(p.idle[:i], p.idle[i+1:]...)
			w.timer.Stop()
			return w
		}
	}
	return nil
}

// keep lets w wait for a later request, in place of the pool's least recently
// used worker when as many wait as may.
func (p *Pool) keep(w *worker) {
	holds := int64(0)
	if measures {
		// A worker whose memory cannot be told is gone, or about to be.
		if holds = held(w.proc.cmd.Process.Pid); holds < 0 {
			holds = p.keepBytes + 1
		}
	}
	p.mu.Lock()
	if p.closed || w.busy >= p.budget || holds > p.keepBytes || w.proc.evicted.Load() {
		p.mu.Unlock()
		w.close()
		return
	}
	var out *worker
	if len(p.idle) >= p.config.Idle {
		out = p.idle[0]
		out.timer.Stop()
		p.idle = slices.Delete(p.idle, 0, 1)
		p.closing.Add(1)
	}
	p.idle = append(p.idle, w)
	w.timer = time.AfterFunc(p.config.IdleTime, func() { p.expire(w) })
	p.mu.Unlock()
	if out != nil {
		go func() { defer p.closing.Done(); out.close() }()
	}
}

func (p *Pool) expire(w *worker) {
	p.mu.Lock()
	found := false
	for i, other := range p.idle {
		if other == w {
			p.idle = append(p.idle[:i], p.idle[i+1:]...)
			p.closing.Add(1)
			found = true
			break
		}
	}
	p.mu.Unlock()
	if found {
		defer p.closing.Done()
		w.close()
		p.reclaimAfterIdle()
	}
}

// serveSession is the worker's side: requests until the input ends. A request
// the handler refuses ends the worker, as it does a one-request worker.
func serveSession(handle func([]byte) ([]byte, error)) int {
	in := os.Stdin
	var head [4]byte
	for {
		if _, err := io.ReadFull(in, head[:]); err != nil {
			if err == io.EOF {
				return 0
			}
			return 70
		}
		size := binary.BigEndian.Uint32(head[:])
		if size > MaxWireBytes {
			return 70
		}
		input := make([]byte, size)
		if _, err := io.ReadFull(in, input); err != nil {
			return 70
		}
		output, err := handle(input)
		if err != nil || len(output) > MaxResultBytes {
			return 70
		}
		binary.BigEndian.PutUint32(head[:], uint32(len(output)))
		if _, err = os.Stdout.Write(head[:]); err != nil {
			return 70
		}
		if _, err = os.Stdout.Write(output); err != nil {
			return 70
		}
	}
}

// A single-worker budget cannot afford an unrelated cached session alongside
// a new process. Wait for any timer-driven exit too, before forking.
func (p *Pool) beforeStart() {
	if p.config.PoolBytes <= sessionKeepBytes {
		p.DropIdle()
		if p.config.Concurrency == 1 {
			p.closing.Wait()
		}
	}
}
