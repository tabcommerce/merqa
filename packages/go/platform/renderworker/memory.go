package renderworker

import (
	"os/exec"
	"runtime/debug"
	"slices"
	"time"
)

// The pool's memory budget. One worker cannot hold more than WorkerBytes: the
// kernel refuses it the memory (limits_linux.go). All of them together are
// held to PoolBytes here: while any worker runs, the pool measures what each
// holds and, over the budget, ends waiting session workers first and then the
// running worker that holds the most, whose request fails with ErrMemory.
//
// Measuring reads /proc, so the budget is enforced on Linux; elsewhere only
// the count of workers bounds what they hold.
const watchEvery = 100 * time.Millisecond

// track accounts for a started worker until untrack.
func (p *Pool) track(cmd *exec.Cmd) *process {
	proc := &process{cmd: cmd}
	p.mu.Lock()
	p.live[proc] = struct{}{}
	start := measures && !p.watching
	if start {
		p.watching = true
	}
	p.mu.Unlock()
	if start {
		go p.watch()
	}
	return proc
}

func (p *Pool) untrack(proc *process) {
	p.mu.Lock()
	delete(p.live, proc)
	p.mu.Unlock()
}

// watch runs while a worker is running; waiting workers do not grow.
func (p *Pool) watch() {
	tick := time.NewTicker(watchEvery)
	defer tick.Stop()
	for range tick.C {
		if !p.trim() {
			return
		}
	}
}

// trim ends workers until the pool is within its memory budget. It reports
// whether a worker is still running.
func (p *Pool) trim() bool {
	p.mu.Lock()
	if len(p.live) == len(p.idle) && int64(len(p.idle))*p.keepBytes <= p.config.PoolBytes {
		p.watching = false
		p.mu.Unlock()
		return false
	}
	waiting := map[*process]bool{}
	for _, w := range p.idle {
		waiting[w.proc] = true
	}
	live := make([]*process, 0, len(p.live))
	for proc := range p.live {
		live = append(live, proc)
	}
	p.mu.Unlock()

	var total int64
	holds := make(map[*process]int64, len(live))
	for _, proc := range live {
		if n := held(proc.cmd.Process.Pid); n > 0 {
			holds[proc] = n
			total += n
		}
	}
	if total <= p.config.PoolBytes {
		return true
	}
	p.mu.Lock()
	var ended []*worker
	for total > p.config.PoolBytes && len(p.idle) > 0 {
		w := p.idle[0]
		w.timer.Stop()
		p.idle = slices.Delete(p.idle, 0, 1)
		p.closing.Add(1)
		ended = append(ended, w)
		total -= holds[w.proc]
	}
	p.mu.Unlock()
	for _, w := range ended {
		w.close()
		p.closing.Done()
	}
	if total <= p.config.PoolBytes {
		return true
	}
	// One at a time: the next measurement tells whether that was enough.
	var most *process
	for _, proc := range live {
		if !waiting[proc] && holds[proc] > 0 && (most == nil || holds[proc] > holds[most]) {
			most = proc
		}
	}
	if most != nil {
		// keep does not let an evicted worker wait, should its request have
		// just finished.
		most.evicted.Store(true)
		_ = most.cmd.Process.Kill()
	}
	return true
}

// Only the last timer-driven exit after a long quiet period should trigger
// scavenging. Expulsions, short custom TTLs and request completions do not.
func (p *Pool) reclaimAfterIdle() {
	p.mu.Lock()
	idle := p.config.IdleTime >= 15*time.Second && !p.closed && len(p.live) == 0 && p.admitted == 0
	p.mu.Unlock()
	if idle {
		debug.FreeOSMemory()
	}
}
