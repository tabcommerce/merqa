package renderworker

import (
	"context"
	"errors"
	"strconv"
	"syscall"
	"testing"
	"time"

	"tabcommerce.io/platform/membudget"
)

func sessionPool(t *testing.T, idle int, idleTime time.Duration) *Pool {
	t.Helper()
	return fixture(t, Config{Concurrency: 2, Queue: 2, WallTime: 2 * time.Second, QueueTime: 100 * time.Millisecond, MaxInput: 1024, MaxOutput: 1024, Idle: idle, IdleTime: idleTime})
}

// opened is a session request for key that sends input; held records what
// each call of the builder was told.
func opened(key, input string, held *[]bool) func() (string, func(bool) ([]byte, error), error) {
	return func() (string, func(bool) ([]byte, error), error) {
		return key, func(h bool) ([]byte, error) {
			if held != nil {
				*held = append(*held, h)
			}
			return []byte(input), nil
		}, nil
	}
}

// session runs one request and reports its output and whether the worker
// that answered held the session.
func session(t *testing.T, p *Pool, scope, key, input string) (string, bool) {
	t.Helper()
	var held []bool
	got, err := p.RunSession(context.Background(), scope, opened(key, input, &held))
	if err != nil {
		t.Fatalf("%s/%s %s: %v", scope, key, input, err)
	}
	return string(got), held[len(held)-1]
}

func gone(pid string) bool {
	n, _ := strconv.Atoi(pid)
	for i := 0; i < 200; i++ {
		if syscall.Kill(n, 0) != nil {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func TestSessionWorkerServesLaterRequestsOfItsScopeAndKey(t *testing.T) {
	p := sessionPool(t, 2, time.Minute)
	first, held := session(t, p, "store-a", "theme-1", "pid")
	if held {
		t.Fatal("a new worker was said to hold the session")
	}
	for round := 2; round <= 4; round++ {
		if pid, held := session(t, p, "store-a", "theme-1", "pid"); pid != first || !held {
			t.Fatalf("round %d: pid %s (first %s) held=%v", round, pid, first, held)
		}
	}
	if served, _ := session(t, p, "store-a", "theme-1", "served"); served != "5" {
		t.Fatalf("served %s requests in one process, want 5", served)
	}
}

// The negative boundary: whatever a worker holds stays with one scope and one
// key. Another scope with the very same key, and the same scope with another
// key, each get a process of their own.
func TestSessionWorkerIsNeverSharedAcrossScopesOrKeys(t *testing.T) {
	p := sessionPool(t, 8, time.Minute)
	seen := map[string]string{}
	for _, c := range [][2]string{{"store-a", "theme-1"}, {"store-b", "theme-1"}, {"store-a", "theme-2"}, {"store-a\x00theme", "1"}, {"store-a", "\x00theme-1"}} {
		pid, held := session(t, p, c[0], c[1], "pid")
		if held {
			t.Fatalf("%q/%q was served by a worker holding another session", c[0], c[1])
		}
		if other, ok := seen[pid]; ok {
			t.Fatalf("%q/%q shared process %s with %s", c[0], c[1], pid, other)
		}
		seen[pid] = c[0] + "/" + c[1]
	}
	// Each still has its own worker afterwards.
	if pid, held := session(t, p, "store-b", "theme-1", "pid"); !held || seen[pid] != "store-b/theme-1" {
		t.Fatalf("store-b: pid %s (%s) held=%v", pid, seen[pid], held)
	}
}

func TestSessionWorkerFailureEndsTheWorkerNotTheStore(t *testing.T) {
	p := sessionPool(t, 2, time.Minute)
	for _, input := range []string{"hang", "crash", "flood", "refuse"} {
		pid, _ := session(t, p, "store-a", "theme-1", "pid")
		var held []bool
		_, err := p.RunSession(context.Background(), "store-a", opened("theme-1", input, &held))
		if err == nil {
			t.Fatalf("%s succeeded", input)
		}
		switch input {
		case "hang":
			// Out of time: not tried again in another worker.
			if !errors.Is(err, context.DeadlineExceeded) || len(held) != 1 {
				t.Fatalf("hang: %v, built %v", err, held)
			}
		case "flood":
			if !errors.Is(err, ErrOutput) || len(held) != 1 {
				t.Fatalf("flood: %v, built %v", err, held)
			}
		default:
			// The kept worker failed, so a new one was asked once.
			if !errors.Is(err, ErrProcess) || len(held) != 2 || !held[0] || held[1] {
				t.Fatalf("%s: %v, built %v", input, err, held)
			}
		}
		if !gone(pid) {
			t.Fatalf("%s: worker %s survived", input, pid)
		}
		if next, held := session(t, p, "store-a", "theme-1", "pid"); held || next == pid {
			t.Fatalf("%s: next request got pid %s (failed %s) held=%v", input, next, pid, held)
		}
	}
}

func TestKeptWorkerThatDiedIsReplacedOnce(t *testing.T) {
	p := sessionPool(t, 2, time.Minute)
	pid, _ := session(t, p, "store-a", "theme-1", "pid")
	n, _ := strconv.Atoi(pid)
	if err := syscall.Kill(n, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	var held []bool
	got, err := p.RunSession(context.Background(), "store-a", opened("theme-1", "pid", &held))
	if err != nil || string(got) == pid || len(held) != 2 || !held[0] || held[1] {
		t.Fatalf("replacement: pid %s (dead %s) built %v err %v", got, pid, held, err)
	}
}

func TestWaitingSessionWorkersAreBounded(t *testing.T) {
	t.Run("the pool", func(t *testing.T) {
		p := sessionPool(t, 2, time.Minute)
		first, _ := session(t, p, "store-a", "k", "pid")
		session(t, p, "store-b", "k", "pid")
		session(t, p, "store-c", "k", "pid")
		if !gone(first) {
			t.Fatal("the pool kept more waiting workers than configured")
		}
		for _, store := range []string{"store-b", "store-c"} {
			if _, held := session(t, p, store, "k", "pid"); !held {
				t.Fatalf("%s lost its worker", store)
			}
		}
	})
	t.Run("idle time", func(t *testing.T) {
		p := sessionPool(t, 2, 50*time.Millisecond)
		pid, _ := session(t, p, "store-a", "k", "pid")
		if !gone(pid) {
			t.Fatal("a worker waited past its idle time")
		}
		if next, held := session(t, p, "store-a", "k", "pid"); held || next == pid {
			t.Fatalf("after the idle time: pid %s held=%v", next, held)
		}
	})
	t.Run("busy budget", func(t *testing.T) {
		p := sessionPool(t, 2, time.Minute)
		p.budget = time.Nanosecond
		pid, _ := session(t, p, "store-a", "k", "pid")
		if !gone(pid) {
			t.Fatal("a worker past its busy budget was kept")
		}
	})
}

func TestSessionsOffGiveEveryRequestItsOwnProcess(t *testing.T) {
	p := sessionPool(t, 0, 0)
	first, held := session(t, p, "store-a", "k", "pid")
	second, heldAgain := session(t, p, "store-a", "k", "pid")
	if first == second || held || heldAgain || !gone(first) || !gone(second) {
		t.Fatalf("pids %s %s held %v %v", first, second, held, heldAgain)
	}
}

func TestClosedPoolKeepsNoWorker(t *testing.T) {
	p := sessionPool(t, 2, time.Minute)
	pid, _ := session(t, p, "store-a", "k", "pid")
	p.Close()
	if syscall.Kill(mustAtoi(t, pid), 0) == nil {
		t.Fatal("a waiting worker outlived Close")
	}
	next, held := session(t, p, "store-a", "k", "pid")
	if held || !gone(next) {
		t.Fatalf("after Close: pid %s held=%v", next, held)
	}
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// A session request passes the same admission as any other: past the queue it
// is refused before its snapshot is opened.
func TestSessionRequestIsAdmittedBeforeItIsOpened(t *testing.T) {
	p := fixture(t, Config{Concurrency: 1, Queue: 1, WallTime: 2 * time.Second, QueueTime: 100 * time.Millisecond, MaxInput: 1024, MaxOutput: 1024, Idle: 1})
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := p.RunSession(context.Background(), "store-a", func() (string, func(bool) ([]byte, error), error) {
			close(entered)
			<-release
			return opened("k", "healthy", nil)()
		})
		done <- err
	}()
	<-entered
	opens := 0
	_, err := p.RunSession(context.Background(), "store-a", func() (string, func(bool) ([]byte, error), error) {
		opens++
		return opened("k", "healthy", nil)()
	})
	if !errors.Is(err, ErrBusy) || opens != 0 {
		t.Fatalf("past its wait in the queue: %v, opened %d times", err, opens)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := p.RunSession(context.Background(), "store-a", opened("", "healthy", nil)); !errors.Is(err, ErrInput) {
		t.Fatalf("empty key: %v", err)
	}
}

func TestSessionPanicReapsBorrowedProcess(t *testing.T) {
	p := sessionPool(t, 1, time.Minute)
	pid, _ := session(t, p, "scope", "key", "pid")
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("missing panic")
			}
		}()
		_, _ = p.RunSession(t.Context(), "scope", func() (string, func(bool) ([]byte, error), error) {
			return "key", func(bool) ([]byte, error) { panic("build") }, nil
		})
	}()
	if !gone(pid) {
		t.Fatal("untracked live worker after builder panic")
	}
}

func TestBudgetReleasedOnBuildFailure(t *testing.T) {
	b := membudget.New(256<<20, 2)
	membudget.Install(b)
	defer membudget.Install(nil)
	p := fixture(t, Config{Concurrency: 1, PoolBytes: 64 << 20})
	for _, fail := range []bool{false, true} {
		func() {
			defer func() {
				if got := recover(); (got != nil) != fail {
					t.Errorf("panic=%v", got)
				}
			}()
			_, err := p.Run(t.Context(), "store", func() ([]byte, error) {
				if fail {
					panic("builder")
				}
				return nil, ErrInput
			})
			if !errors.Is(err, ErrInput) {
				t.Error(err)
			}
		}()
		release, err := b.Acquire(t.Context(), 100<<20, membudget.Background, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
}
