package renderworker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"tabcommerce.io/platform/membudget"
)

func TestRenderWorkerProcess(t *testing.T) {
	if !slices.Contains(os.Args, "worker-fixture") {
		return
	}
	served := 0
	os.Exit(Serve(func(raw []byte) ([]byte, error) {
		served++
		input := string(raw)
		// "hold:<MiB>:<duration>" keeps that much memory, waits and answers.
		if parts := strings.Split(input, ":"); len(parts) == 3 && parts[0] == "hold" {
			size, _ := strconv.Atoi(parts[1])
			wait, _ := time.ParseDuration(parts[2])
			hoard = make([]byte, size<<20)
			for i := range hoard {
				hoard[i] = 1
			}
			time.Sleep(wait)
			return []byte("holding"), nil
		}
		switch input {
		case "limits":
			return probeLimits()
		case "pid":
			return []byte(strconv.Itoa(os.Getpid())), nil
		case "served":
			return []byte(strconv.Itoa(served)), nil
		case "refuse":
			return nil, errors.New("refused")
		case "memory":
			return consumeMemory()
		case "env":
			return []byte(strings.Join(os.Environ(), "\n")), nil
		case "crash":
			fmt.Fprintln(os.Stderr, "private-render-diagnostic")
			os.Exit(71)
		case "hang":
			for {
				time.Sleep(time.Hour)
			}
		case "spin":
			for n := 0; ; n++ {
				spun = n
			}
		case "slow":
			time.Sleep(40 * time.Millisecond)
		case "flood":
			return bytes.Repeat([]byte("x"), 1<<20), nil
		}
		return raw, nil
	}))
}

// hoard is what a "hold" request leaves in the worker's memory; spun keeps the
// "spin" loop from being compiled away.
var (
	hoard []byte
	spun  int
)

// consumeMemory holds more than any worker of these tests may.
func consumeMemory() ([]byte, error) {
	var retained [][]byte
	for i := 0; i < 1024; i++ {
		b := make([]byte, 1<<20)
		for j := range b {
			b[j] = 1
		}
		retained = append(retained, b)
	}
	return []byte(strconv.Itoa(len(retained))), nil
}

func fixture(t *testing.T, c Config) *Pool {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c.Program, c.Args = exe, []string{"-test.run=^TestRenderWorkerProcess$", "--", "worker-fixture"}
	p, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func workerPool(t *testing.T) *Pool {
	t.Helper()
	return fixture(t, Config{Concurrency: 2, Queue: 2, WallTime: 2 * time.Second, QueueTime: 100 * time.Millisecond, MaxInput: 1024, MaxOutput: 1024})
}

// The acceptance case for platform secrets: whatever the store's process has
// in its environment, a worker is started with the two Go runtime settings
// and nothing else.
func TestWorkerEnvironmentCarriesNoServiceConfiguration(t *testing.T) {
	for _, key := range []string{"SEALING_KEY", "POSTGRES_DSN", "PAYMENTS_POSTGRES_DSN", "ADMIN_SETUP_TOKEN", "S3_SECRET_ACCESS_KEY", "SMTP_PASSWORD", "PW_RENDER_SECRET"} {
		t.Setenv(key, "must-not-reach-worker")
	}
	p := fixture(t, Config{MaxOutput: 64 << 10, Idle: 1})
	once, err := p.Execute(context.Background(), "store", []byte("env"))
	if err != nil {
		t.Fatal(err)
	}
	kept, _ := session(t, p, "store", "k", "env")
	for name, got := range map[string]string{"one-request worker": string(once), "session worker": kept} {
		var keys []string
		for line := range strings.Lines(got) {
			key, _, _ := strings.Cut(line, "=")
			keys = append(keys, key)
		}
		slices.Sort(keys)
		if !slices.Equal(keys, []string{"GOMAXPROCS", "GOMEMLIMIT"}) || strings.Contains(got, "must-not-reach-worker") {
			t.Fatalf("%s inherited %q", name, got)
		}
	}
}

func TestWorkerFailureEndsTheWorkerNotTheStore(t *testing.T) {
	p := workerPool(t)
	for _, input := range []string{"crash", "hang", "spin", "flood", strings.Repeat("x", 1025)} {
		if _, err := p.Execute(context.Background(), "store", []byte(input)); err == nil {
			t.Fatalf("accepted %s", input[:min(8, len(input))])
		}
		if got, err := p.Execute(context.Background(), "store", []byte("healthy")); err != nil || string(got) != "healthy" {
			t.Fatalf("after %s the next render failed: %q %v", input[:min(8, len(input))], got, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Execute(ctx, "store", []byte("healthy")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

// A render that never finishes, sleeping or spinning, is ended at the wall
// time; the renders beside it are not held up.
func TestRunawayWorkerEndsAtWallTimeWhileOthersRender(t *testing.T) {
	p := fixture(t, Config{Concurrency: 3, WallTime: 400 * time.Millisecond, MaxInput: 1024, MaxOutput: 1024})
	runaway := make(chan error, 2)
	started := time.Now()
	for _, input := range []string{"hang", "spin"} {
		go func() {
			_, err := p.Execute(context.Background(), "store", []byte(input))
			runaway <- err
		}()
	}
	for n := 0; n < 5; n++ {
		if got, err := p.Execute(context.Background(), "store", []byte("healthy")); err != nil || string(got) != "healthy" {
			t.Fatalf("a render beside the runaway ones: %q %v", got, err)
		}
	}
	for n := 0; n < 2; n++ {
		if err := <-runaway; !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("runaway render: %v", err)
		}
	}
	if took := time.Since(started); took > 3*time.Second {
		t.Fatalf("runaway renders took %s to end", took)
	}
}

func TestWorkerFailureReportsExitStatusWithoutStderr(t *testing.T) {
	p := workerPool(t)
	_, err := p.Execute(context.Background(), "startup", []byte("crash"))
	if !errors.Is(err, ErrProcess) || !strings.Contains(err.Error(), "exit status 71") {
		t.Fatalf("missing safe process status: %v", err)
	}
	if strings.Contains(err.Error(), "private-render-diagnostic") {
		t.Fatal("worker stderr escaped")
	}
}

// The burst a one-CPU store meets: 32 renders at once with two workers. They
// wait their turn; none is refused.
func TestBurstBeyondTheWorkersQueuesInsteadOfBeingRefused(t *testing.T) {
	p := fixture(t, Config{Concurrency: 2, Queue: 30, WallTime: 2 * time.Second, QueueTime: 5 * time.Second, MaxInput: 1024, MaxOutput: 1024})
	var burst sync.WaitGroup
	failed := make(chan error, 32)
	for n := 0; n < 32; n++ {
		burst.Go(func() {
			if got, err := p.Execute(context.Background(), "store", []byte("slow")); err != nil || string(got) != "slow" {
				failed <- fmt.Errorf("%q %v", got, err)
			}
		})
	}
	burst.Wait()
	close(failed)
	for err := range failed {
		t.Fatalf("a queued render was not served: %v", err)
	}
}

// Past the queue, and past the time a render may wait in it, a request is
// refused before its snapshot is built.
func TestRequestBeyondTheQueueOrItsWaitIsBusy(t *testing.T) {
	p := fixture(t, Config{Concurrency: 1, Queue: 1, WallTime: 2 * time.Second, QueueTime: 150 * time.Millisecond, MaxInput: 1024, MaxOutput: 1024})
	entered, release, first := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := p.Run(context.Background(), "store", func() ([]byte, error) { close(entered); <-release; return []byte("healthy"), nil })
		first <- err
	}()
	<-entered
	// One waits its whole time in the queue.
	waited := make(chan error, 1)
	started := time.Now()
	go func() {
		_, err := p.Run(context.Background(), "store", func() ([]byte, error) { return nil, errors.New("built without a worker") })
		waited <- err
	}()
	for p.waiting() != 1 {
		time.Sleep(time.Millisecond)
	}
	// The queue is full: the next is refused at once.
	built := false
	if _, err := p.Run(context.Background(), "store", func() ([]byte, error) { built = true; return nil, nil }); !errors.Is(err, ErrBusy) || built {
		t.Fatalf("beyond the queue: built=%v err=%v", built, err)
	}
	if err := <-waited; !errors.Is(err, ErrBusy) || time.Since(started) < 150*time.Millisecond {
		t.Fatalf("queued render: %v after %s", err, time.Since(started))
	}
	// A visitor who leaves while waiting is not counted as busy.
	ctx, cancel := context.WithCancel(context.Background())
	left := make(chan error, 1)
	go func() {
		_, err := p.Run(ctx, "store", func() ([]byte, error) { return nil, nil })
		left <- err
	}()
	for p.waiting() != 1 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-left; !errors.Is(err, context.Canceled) {
		t.Fatalf("a visitor who left: %v", err)
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if got, err := p.Execute(context.Background(), "store", []byte("healthy")); err != nil || string(got) != "healthy" {
		t.Fatalf("after the queue emptied: %q %v", got, err)
	}
}

// waiting counts the admitted requests that hold no worker slot.
func (p *Pool) waiting() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.admitted - len(p.slots)
}

func TestRenderWorkerConfigFromEnv(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(k string) string { return values[k] }
	}
	derived := func(m Machine) Config {
		t.Helper()
		c, err := ConfigFromEnv(env(nil), m)
		if err != nil {
			t.Fatalf("%+v: %v", m, err)
		}
		return c
	}
	// The hosted shape: one CPU and 512 MiB. One render runs, 32 wait for up
	// to three seconds, and the workers together get what the store's own
	// processes leave.
	c := derived(Machine{CPUs: 1, Memory: 512 << 20})
	if c.Concurrency != 1 || c.Queue != 32 || c.QueueTime != 3*time.Second || c.Idle != 1 || c.IdleTime != time.Minute || c.PoolBytes != 256<<20 || c.WorkerBytes != 256<<20 {
		t.Fatalf("1 CPU, 512 MiB: %+v", c)
	}
	// Many host CPUs behind a small memory limit: memory decides.
	if c = derived(Machine{CPUs: 20, Memory: 512 << 20}); c.Concurrency != 4 || c.PoolBytes != 256<<20 {
		t.Fatalf("20 CPUs, 512 MiB: %+v", c)
	}
	// The process's own GOMEMLIMIT is what the store is promised.
	if c = derived(Machine{CPUs: 2, Memory: 512 << 20, GoLimit: 200 << 20}); c.PoolBytes != (512-200-96)<<20 || c.Concurrency != 2 {
		t.Fatalf("GOMEMLIMIT 200 MiB: %+v", c)
	}
	if c = derived(Machine{CPUs: 8, Memory: 8 << 30}); c.Concurrency != 8 || c.Queue != 256 || c.Idle != 8 || c.PoolBytes != 4<<30 || c.WorkerBytes != DefaultWorkerBytes {
		t.Fatalf("8 CPUs, 8 GiB: %+v", c)
	}
	if c = derived(Machine{CPUs: 64, Memory: 64 << 30}); c.Concurrency != 16 || c.Queue != 512 {
		t.Fatalf("64 CPUs: %+v", c)
	}
	// A machine too small for the store still renders, one at a time.
	if c = derived(Machine{CPUs: 1, Memory: 128 << 20}); c.Concurrency != 1 || c.PoolBytes != 64<<20 || c.WorkerBytes != 64<<20 {
		t.Fatalf("128 MiB: %+v", c)
	}
	// Unknown memory uses the same capacity as the store's fallback machine.
	if c = derived(Machine{CPUs: 4}); c.Concurrency != 4 || c.PoolBytes != 256<<20 || c.WorkerBytes != 256<<20 {
		t.Fatalf("unknown memory: %+v", c)
	}
	c, err := ConfigFromEnv(env(map[string]string{"RENDER_WORKER_CONCURRENCY": "6", "RENDER_WORKER_QUEUE": "10", "RENDER_WORKER_QUEUE_TIME": "2s", "RENDER_WORKER_MEMORY_MB": "300"}), Machine{CPUs: 8, Memory: 8 << 30})
	if err != nil || c.Concurrency != 6 || c.Queue != 10 || c.QueueTime != 2*time.Second || c.PoolBytes != 300<<20 || c.WorkerBytes != 300<<20 {
		t.Fatalf("configured: %+v %v", c, err)
	}
	c, err = ConfigFromEnv(env(map[string]string{"RENDER_WORKER_IDLE": "0", "RENDER_WORKER_IDLE_TIME": "20s"}), Machine{CPUs: 8})
	if err != nil || c.Idle != 0 || c.IdleTime != 20*time.Second {
		t.Fatalf("sessions off: %+v %v", c, err)
	}
	for _, bad := range []map[string]string{
		{"RENDER_WORKER_CONCURRENCY": "x"},
		{"RENDER_WORKER_CONCURRENCY": "40"},
		{"RENDER_WORKER_QUEUE": "600"},
		{"RENDER_WORKER_QUEUE_TIME": "10s"},
		{"RENDER_WORKER_MEMORY_MB": "8"},
		{"RENDER_WORKER_IDLE": "-1"},
		{"RENDER_WORKER_IDLE": "65"},
		{"RENDER_WORKER_IDLE_TIME": "1h"},
	} {
		if _, err := ConfigFromEnv(env(bad), Machine{CPUs: 8, Memory: 8 << 30}); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	// Every derived configuration is one the pool accepts.
	exe, _ := os.Executable()
	for _, m := range []Machine{{CPUs: 1, Memory: 128 << 20}, {CPUs: 1, Memory: 512 << 20}, {CPUs: 64, Memory: 64 << 30}, {CPUs: 4}} {
		c := derived(m)
		c.Program = exe
		if _, err := New(c); err != nil {
			t.Fatalf("%+v derives a configuration the pool refuses: %+v", m, c)
		}
	}
}

func TestUnknownMemoryAdmitsStorefrontRender(t *testing.T) {
	previous := membudget.Store()
	membudget.Install(membudget.New(0, 64))
	t.Cleanup(func() { membudget.Install(previous) })
	for _, cpus := range []int{1, 4, 16} {
		c, err := ConfigFromEnv(func(string) string { return "" }, Machine{CPUs: cpus})
		if err != nil {
			t.Fatal(err)
		}
		c.Program = os.Args[0]
		p, err := New(c)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		release, err := p.admit(t.Context(), "store")
		if err != nil {
			t.Fatalf("%d CPUs, unknown memory: %v", cpus, err)
		}
		release()
	}
}

func TestSmallHeapCannotExpandRenderPool(t *testing.T) {
	c, err := ConfigFromEnv(func(string) string { return "" }, Machine{CPUs: 2, Memory: 256 << 20, GoLimit: 60 << 20})
	if err != nil || c.Concurrency != 1 || c.PoolBytes != 64<<20 {
		t.Fatalf("%+v %v", c, err)
	}
}
