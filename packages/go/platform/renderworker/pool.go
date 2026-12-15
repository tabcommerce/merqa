// Package renderworker runs bounded render processes.
// A worker is a process of its own with none of the service's
// configuration or credentials in its environment. What it may use is bounded
// three ways: by the kernel (limits_linux.go: memory, CPU time, files), by the
// pool (how many run at once, how long one may run, how much memory all of
// them hold together) and by the budgets of the engine it runs.
//
// A worker serves one request and terminates, unless the caller asks for a
// session (session.go): then it may stay and serve later requests of the same
// scope and session key. No worker, and nothing a worker holds, is ever reused
// across scopes.
package renderworker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tabcommerce.io/platform/membudget"
	"tabcommerce.io/themeproto"
)

var (
	ErrBusy    = errors.New("render worker capacity unavailable")
	ErrInput   = errors.New("render worker input exceeds budget")
	ErrOutput  = errors.New("render worker output exceeds budget")
	ErrProcess = errors.New("render worker failed")
	// ErrMemory: the pool ended the worker because the workers together held
	// more than the pool may. It is an ErrProcess.
	ErrMemory = fmt.Errorf("%w: memory budget exceeded", ErrProcess)
)

const MaxWireBytes = themeproto.MaxWireBytes
const MaxResultBytes = themeproto.MaxResultBytes

type Config struct {
	Program            string
	Args               []string
	Concurrency, Queue int
	// WallTime bounds one request in a worker; QueueTime how long a request
	// may wait for a free worker before it is refused with ErrBusy.
	WallTime, QueueTime time.Duration
	MaxInput, MaxOutput int
	// WorkerBytes is the memory one worker may hold, PoolBytes what all of
	// them may hold together (0: Concurrency × WorkerBytes).
	WorkerBytes, PoolBytes int64
	// Idle is how many session workers may wait for a later request (0: every
	// request gets its own process); IdleTime is how long one may wait.
	Idle     int
	IdleTime time.Duration
}
type Pool struct {
	config Config
	// env is all a worker inherits: no service configuration or credentials.
	env   []string
	slots chan struct{}
	mu    sync.Mutex
	// admitted counts the running and the queued requests.
	admitted int
	// live holds every worker process, running or waiting; watching is set
	// while a goroutine holds them to the memory budget (memory.go).
	live     map[*process]struct{}
	watching bool
	// idle holds the session workers waiting for a request, least recently
	// used first; closing counts the ones being terminated.
	idle    []*worker
	closing sync.WaitGroup
	closed  bool
	// budget is the busy time, and keepBytes the memory, past which a session
	// worker is not kept.
	budget    time.Duration
	keepBytes int64
}

// process is one worker process the pool accounts for.
type process struct {
	cmd *exec.Cmd
	// evicted is set when the pool ended it for the memory budget.
	evicted atomic.Bool
}

const (
	maxConcurrency = 16
	maxQueue       = 512
	maxQueueTime   = 5 * time.Second
	maxWallTime    = 10 * time.Second
	maxIdle        = 64
	maxIdleTime    = 10 * time.Minute
	// DefaultWorkerBytes is what one worker may hold; a render of the Base
	// theme holds 15-45 MiB (measured 2026-11-27 and 2026-12-10).
	DefaultWorkerBytes = 384 << 20
	minWorkerBytes     = 32 << 20
)

var errCapacity = errors.New("capacity out of range")

func (c Config) validate() error {
	if c.Concurrency < 1 || c.Concurrency > maxConcurrency || c.Queue < 0 || c.Queue > maxQueue || c.QueueTime < time.Millisecond || c.QueueTime > maxQueueTime {
		return errCapacity
	}
	if c.Idle < 0 || c.Idle > maxIdle || (c.Idle > 0 && (c.IdleTime < time.Millisecond || c.IdleTime > maxIdleTime)) {
		return errCapacity
	}
	if c.WorkerBytes < minWorkerBytes || c.PoolBytes < c.WorkerBytes {
		return errCapacity
	}
	return nil
}

func New(c Config) (*Pool, error) {
	if !filepath.IsAbs(c.Program) {
		return nil, ErrProcess
	}
	if c.Concurrency == 0 {
		c.Concurrency = 2
	}
	if c.Queue == 0 {
		c.Queue = 16
	}
	if c.WallTime == 0 {
		c.WallTime = 3 * time.Second
	}
	if c.QueueTime == 0 {
		c.QueueTime = 3 * time.Second
	}
	if c.MaxInput == 0 {
		c.MaxInput = MaxWireBytes
	}
	if c.MaxOutput == 0 {
		c.MaxOutput = MaxResultBytes
	}
	if c.WorkerBytes == 0 {
		c.WorkerBytes = DefaultWorkerBytes
		if c.PoolBytes > 0 {
			c.WorkerBytes = min(c.WorkerBytes, c.PoolBytes)
		}
	}
	if c.PoolBytes == 0 {
		c.PoolBytes = int64(c.Concurrency) * c.WorkerBytes
	}
	if c.Idle > 0 && c.IdleTime == 0 {
		c.IdleTime = time.Minute
	}
	if c.validate() != nil || c.MaxInput < 1 || c.MaxInput > MaxWireBytes || c.MaxOutput < 1 || c.MaxOutput > MaxResultBytes || c.WallTime < time.Millisecond || c.WallTime > maxWallTime {
		return nil, ErrProcess
	}
	c.Args = append([]string(nil), c.Args...)
	// The Go runtime collects harder from two thirds of what the kernel allows,
	// so an ordinary render stays clear of the hard limit.
	soft := c.WorkerBytes / 3 * 2
	if c.PoolBytes <= 256<<20 {
		soft = min(soft, 72<<20)
	}
	env := []string{"GOMAXPROCS=2", "GOMEMLIMIT=" + strconv.FormatInt(soft, 10)}
	return &Pool{config: c, env: env, slots: make(chan struct{}, c.Concurrency), live: map[*process]struct{}{}, budget: sessionBusy, keepBytes: sessionKeepBytes}, nil
}

// Config reports the capacity the pool runs with, defaults filled in.
func (p *Pool) Config() Config { return p.config }

func (p *Pool) Execute(ctx context.Context, scope string, input []byte) ([]byte, error) {
	if len(input) > p.config.MaxInput {
		return nil, ErrInput
	}
	return p.Run(ctx, scope, func() ([]byte, error) { return input, nil })
}

// Run admits a request before materializing its snapshot and serialized data.
func (p *Pool) Run(ctx context.Context, scope string, build func() ([]byte, error)) ([]byte, error) {
	release, err := p.admit(ctx, scope)
	if err != nil {
		return nil, err
	}
	defer release()
	input, err := build()
	if err != nil {
		return nil, err
	}
	return p.once(ctx, input)
}

// admit waits for a free worker slot; the caller releases it. A request past
// the running ones waits in the queue for up to QueueTime; only one that finds
// the queue full, or that waited that long, is refused.
func (p *Pool) admit(ctx context.Context, scope string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if scope == "" || len(scope) > 128 {
		return nil, ErrInput
	}
	p.mu.Lock()
	if p.admitted >= p.config.Concurrency+p.config.Queue {
		p.mu.Unlock()
		return nil, ErrBusy
	}
	p.admitted++
	p.mu.Unlock()
	leave := func() {
		p.mu.Lock()
		p.admitted--
		p.mu.Unlock()
	}
	// Take a share of the pool before occupying a slot or building the snapshot.
	queued, cancel := context.WithTimeout(ctx, p.config.QueueTime)
	defer cancel()
	share := max(sessionKeepBytes, min(p.config.WorkerBytes, p.config.PoolBytes/int64(p.config.Concurrency)))
	giveBack, err := membudget.Store().Acquire(queued, share, membudget.RenderPriority(ctx), p.config.QueueTime)
	if err == nil {
		select {
		case p.slots <- struct{}{}:
			return func() { <-p.slots; giveBack(); leave() }, nil
		case <-queued.Done():
			giveBack()
		}
	}
	leave()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, ErrBusy
}

// arguments are what a worker is started with: its mode and its limits.
func (p *Pool) arguments(session bool) []string {
	args := append([]string(nil), p.config.Args...)
	cpu := max(requestCPU, int(p.config.WallTime/time.Second)+1)
	if session {
		args, cpu = append(args, sessionFlag), sessionCPU
	}
	return append(args, cpuFlag+strconv.Itoa(cpu), memoryFlag+strconv.FormatInt(p.config.WorkerBytes, 10))
}

// once runs input in a process of its own.
func (p *Pool) once(ctx context.Context, input []byte) ([]byte, error) {
	if len(input) > p.config.MaxInput {
		return nil, ErrInput
	}
	p.beforeStart()
	bounded, cancel := context.WithTimeout(ctx, p.config.WallTime)
	defer cancel()
	cmd := exec.CommandContext(bounded, p.config.Program, p.arguments(false)...)
	cmd.Env = p.env
	cmd.Stdin = bytes.NewReader(input)
	cmd.WaitDelay = 500 * time.Millisecond
	output := &limitedOutput{max: p.config.MaxOutput, cancel: cancel}
	cmd.Stdout = output
	// Engine diagnostics are returned in the typed response. Panic/runtime
	// stderr may contain data; never copy it into the host's logs or errors.
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProcess, err)
	}
	proc := p.track(cmd)
	err := cmd.Wait()
	p.untrack(proc)
	switch {
	case output.overflow:
		return nil, ErrOutput
	case err == nil:
		return output.buffer.Bytes(), nil
	case proc.evicted.Load():
		return nil, ErrMemory
	case bounded.Err() != nil:
		return nil, bounded.Err()
	}
	return nil, fmt.Errorf("%w: %v", ErrProcess, err)
}

type limitedOutput struct {
	buffer   bytes.Buffer
	max      int
	overflow bool
	cancel   context.CancelFunc
}

func (w *limitedOutput) Write(b []byte) (int, error) {
	if len(b) > w.max-w.buffer.Len() {
		w.overflow = true
		w.cancel()
		return 0, ErrOutput
	}
	return w.buffer.Write(b)
}

const (
	cpuFlag    = "--render-worker-cpu="
	memoryFlag = "--render-worker-memory="
	// maxThreads and maxStack bound what the Go runtime of one worker may
	// start and how deep one goroutine may recurse; past either it ends
	// itself. The kernel's own process limit (RLIMIT_NPROC) counts every
	// process of the user on the host, the store's and other containers'
	// included, so it cannot bound one worker.
	maxThreads = 32
	maxStack   = 64 << 20
	// requestDeadline ends a worker whose request outlives every WallTime a
	// host may set, should the host not be there to end it.
	requestDeadline = maxWallTime + 2*time.Second
)

// Serve handles one input, writes one bounded result and terminates; started
// for a session, it handles one input after another until its input ends. The
// host launches it before loading its own configuration or credentials, and
// it bounds itself before it reads a request.
func Serve(handle func([]byte) ([]byte, error)) int {
	session, cpu, memory := false, requestCPU, int64(DefaultWorkerBytes)
	for _, arg := range os.Args[1:] {
		if arg == sessionFlag {
			session = true
		}
		if raw, ok := strings.CutPrefix(arg, cpuFlag); ok {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				return 72
			}
			cpu = n
		}
		if raw, ok := strings.CutPrefix(arg, memoryFlag); ok {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n < minWorkerBytes {
				return 72
			}
			memory = n
		}
	}
	debug.SetMaxThreads(maxThreads)
	debug.SetMaxStack(maxStack)
	if limit(uint64(cpu), memory) != nil {
		return 72
	}
	bounded := func(input []byte) ([]byte, error) {
		defer time.AfterFunc(requestDeadline, func() { os.Exit(73) }).Stop()
		return handle(input)
	}
	if session {
		return serveSession(bounded)
	}
	input, err := io.ReadAll(io.LimitReader(os.Stdin, MaxWireBytes+1))
	if err != nil || len(input) > MaxWireBytes {
		return 70
	}
	output, err := bounded(input)
	if err != nil || len(output) > MaxResultBytes {
		return 70
	}
	if _, err = os.Stdout.Write(output); err != nil {
		return 70
	}
	return 0
}
