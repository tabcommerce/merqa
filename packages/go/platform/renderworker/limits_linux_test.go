package renderworker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// probeLimits runs in a worker and reports what the kernel allows it.
func probeLimits() ([]byte, error) {
	report := []string{}
	for name, resource := range map[string]int{"cpu": unix.RLIMIT_CPU, "tasks": unix.RLIMIT_NPROC, "files": unix.RLIMIT_NOFILE, "fsize": unix.RLIMIT_FSIZE, "core": unix.RLIMIT_CORE} {
		var l unix.Rlimit
		if err := unix.Getrlimit(resource, &l); err != nil {
			return nil, err
		}
		report = append(report, fmt.Sprintf("%s=%d/%d", name, l.Cur, l.Max))
	}
	pages, err := statm(0)
	if err != nil {
		return nil, err
	}
	for name, c := range map[string]struct {
		resource int
		used     int64
	}{"data": {unix.RLIMIT_DATA, pages[5]}, "address": {unix.RLIMIT_AS, pages[0]}} {
		var l unix.Rlimit
		if err := unix.Getrlimit(c.resource, &l); err != nil {
			return nil, err
		}
		if l.Cur != l.Max || l.Max == unix.RLIM_INFINITY {
			return []byte(name + " is not limited"), nil
		}
		// The room left, in MiB: what the worker was given, less what it has
		// mapped since it set the limit.
		report = append(report, fmt.Sprintf("%s-room=%d", name, (int64(l.Max)-c.used)>>20))
	}
	adj, _ := os.ReadFile("/proc/self/oom_score_adj")
	report = append(report, "oom="+strings.TrimSpace(string(adj)))
	return []byte(strings.Join(report, " ")), nil
}

// Every worker, on every Linux host and without any privilege, runs under the
// kernel limits: no cgroup, namespace or seccomp profile is involved.
func TestWorkerBoundsItselfWithKernelLimits(t *testing.T) {
	p := fixture(t, Config{WallTime: 4500 * time.Millisecond, WorkerBytes: 96 << 20, MaxOutput: 1024, Idle: 1})
	got, err := p.Execute(context.Background(), "store", []byte("limits"))
	if err != nil {
		t.Fatal(err)
	}
	report := map[string]string{}
	for _, field := range strings.Fields(string(got)) {
		key, value, _ := strings.Cut(field, "=")
		report[key] = value
	}
	// A one-request worker may use its wall time in CPU seconds, rounded up.
	if report["cpu"] != "5/5" || report["fsize"] != "0/0" || report["core"] != "0/0" || report["oom"] != "1000" {
		t.Fatalf("limits: %s", got)
	}
	var soft, hard uint64
	if _, err := fmt.Sscanf(report["files"], "%d/%d", &soft, &hard); err != nil || soft > 64 || hard > 64 {
		t.Fatalf("file limit: %s", got)
	}
	var data, address int
	fmt.Sscan(report["data-room"], &data)
	fmt.Sscan(report["address-room"], &address)
	if data < 64 || data > 96 || address < 64 || address > 96+128 {
		t.Fatalf("memory room: %s", got)
	}
	kept, _ := session(t, p, "store", "k", "limits")
	if !strings.Contains(kept, "cpu=90/90") {
		t.Fatalf("session worker limits: %s", kept)
	}
}

// A worker that asks for more memory than one worker may hold is refused it by
// the kernel and ends; nothing else is affected.
func TestWorkerOverItsMemoryLimitEndsAlone(t *testing.T) {
	p := fixture(t, Config{WallTime: 10 * time.Second, WorkerBytes: 96 << 20, MaxInput: 1024, MaxOutput: 1024, Idle: 1})
	// The kernel refuses it well inside the pool's budget (two workers' worth),
	// so it is not the pool that ends it.
	if got, err := p.Execute(context.Background(), "store", []byte("memory")); !errors.Is(err, ErrProcess) || errors.Is(err, ErrMemory) {
		t.Fatalf("a worker held more than it may: %q %v", got, err)
	}
	if got, err := p.Execute(context.Background(), "store", []byte("healthy")); err != nil || string(got) != "healthy" {
		t.Fatalf("the next render: %q %v", got, err)
	}
	if _, err := p.RunSession(context.Background(), "store", opened("k", "memory", nil)); !errors.Is(err, ErrProcess) || errors.Is(err, ErrMemory) {
		t.Fatalf("a session worker held more than it may: %v", err)
	}
	if got, held := session(t, p, "store", "k", "served"); got != "1" || held {
		t.Fatalf("after the memory limit: served %s held=%v", got, held)
	}
}

// The workers together stay within the pool's budget: over it, the running
// worker that holds the most is ended and its request fails with ErrMemory,
// while the smaller render beside it finishes.
func TestPoolMemoryBudgetEndsTheWorkerHoldingTheMost(t *testing.T) {
	p := fixture(t, Config{Concurrency: 2, WallTime: 10 * time.Second, WorkerBytes: 128 << 20, PoolBytes: 128 << 20, MaxInput: 1024, MaxOutput: 1024})
	large, small := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := p.Execute(context.Background(), "store", []byte("hold:100:5s"))
		large <- err
	}()
	go func() {
		_, err := p.Execute(context.Background(), "store", []byte("hold:40:1500ms"))
		small <- err
	}()
	if err := <-large; !errors.Is(err, ErrMemory) {
		t.Fatalf("the worker holding the most: %v", err)
	}
	if err := <-small; err != nil {
		t.Fatalf("the render beside it: %v", err)
	}
}

// Waiting session workers give way first: a running render is not ended while
// ending workers nobody is waiting on is enough.
func TestPoolMemoryBudgetEndsWaitingWorkersFirst(t *testing.T) {
	p := fixture(t, Config{Concurrency: 2, WallTime: 10 * time.Second, WorkerBytes: 128 << 20, PoolBytes: 128 << 20, MaxInput: 1024, MaxOutput: 1024, Idle: 2, IdleTime: time.Minute})
	if got, _ := session(t, p, "store", "waiting", "hold:40:0s"); got != "holding" {
		t.Fatal(got)
	}
	waiting, held := session(t, p, "store", "waiting", "pid")
	if !held {
		t.Fatal("a worker holding 40 MiB was not kept")
	}
	if got, _ := session(t, p, "store", "running", "hold:100:1s"); got != "holding" {
		t.Fatalf("the running render: %s", got)
	}
	if !gone(waiting) {
		t.Fatal("the waiting worker outlived the budget")
	}
}

// A worker left holding more than a waiting worker may is not kept.
func TestSessionWorkerHoldingTooMuchIsNotKept(t *testing.T) {
	p := fixture(t, Config{WallTime: 10 * time.Second, MaxInput: 1024, MaxOutput: 1024, Idle: 2, IdleTime: time.Minute})
	if got, _ := session(t, p, "store", "k", "hold:96:0s"); got != "holding" {
		t.Fatal(got)
	}
	if got, held := session(t, p, "store", "k", "served"); got != "1" || held {
		t.Fatalf("after holding 96 MiB: served %s held=%v", got, held)
	}
}

// Other processes using the store's UID may sit outside its PID namespace.
// A worker must retain both inherited NPROC limits regardless of visible load.
func TestWorkerStartsUnderSharedUIDLoad(t *testing.T) {
	var inherited unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NPROC, &inherited); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	release := make(chan struct{})
	var workers sync.WaitGroup
	for range 32 {
		workers.Go(func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			ready <- struct{}{}
			<-release
		})
	}
	defer func() { close(release); workers.Wait() }()
	for range 32 {
		<-ready
	}

	p := fixture(t, Config{WallTime: 5 * time.Second, MaxOutput: 1024})
	got, err := p.Execute(context.Background(), "store", []byte("limits"))
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("tasks=%d/%d", inherited.Cur, inherited.Max)
	if !slices.Contains(strings.Fields(string(got)), want) {
		t.Fatalf("worker changed shared UID limit: want %s, got %s", want, got)
	}
}
