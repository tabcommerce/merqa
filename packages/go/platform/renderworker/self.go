package renderworker

import (
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	"tabcommerce.io/platform/membudget"
)

const Flag = "--merqa-render-worker-v1"

func IsWorker(args []string) bool { return len(args) > 0 && args[0] == Flag }

// Self opens this installation's render command with c's capacity.
func Self(c Config) (*Pool, error) {
	executable, err := program()
	if err != nil {
		return nil, err
	}
	c.Program, c.Args = executable, []string{Flag}
	pool, err := New(c)
	if err != nil {
		return nil, err
	}
	if err := pool.handshake(); err != nil {
		return nil, err
	}
	return pool, nil
}

var shared struct {
	once sync.Once
	pool *Pool
	err  error
}

// Shared is the one pool of this process, with the capacity ConfigFromEnv
// derives for this machine. Every service composed into the process renders
// through it, so one limit on running workers and one memory budget cover the
// whole store.
func Shared() (*Pool, error) {
	shared.once.Do(func() {
		var c Config
		if c, shared.err = ConfigFromEnv(os.Getenv, ThisMachine()); shared.err == nil {
			shared.pool, shared.err = Self(c)
		}
	})
	return shared.pool, shared.err
}

// Machine is what the process may use of its host.
type Machine struct {
	// CPUs it may run on at once: the cgroup's CPU quota rounded up, or the
	// CPU count where there is no quota.
	CPUs int
	// Memory it may hold in bytes: the smaller of the cgroup's memory limit
	// and the physical memory. 0 when neither can be read.
	Memory int64
	// GoLimit is this process's own GOMEMLIMIT in bytes, 0 without one.
	GoLimit int64
}

const (
	// Without a GOMEMLIMIT the store's own processes are left the larger of
	// storeBytes and half the machine. With one, reserve at least that limit
	// plus besideBytes: the payments process, and what a Go process holds
	// outside its heap. The main and the payments process together held
	// 130-170 MiB on a 512 MiB machine (docs/ops/theme-development.md).
	storeBytes  = 256 << 20
	besideBytes = 96 << 20
)

// poolBytes derives what the render workers may hold together. Without a
// measurement, a full default worker would exceed the store's burst budget.
func (m Machine) poolBytes() int64 {
	if m.Memory <= 0 {
		m.Memory = membudget.DefaultMemory
	}
	store := max(storeBytes, m.Memory/2)
	if m.GoLimit > 0 {
		store = max(store, m.GoLimit+besideBytes)
	}
	return max(m.Memory-store, sessionKeepBytes)
}

// ConfigFromEnv reads RENDER_WORKER_CONCURRENCY, _QUEUE, _QUEUE_TIME, _MEMORY_MB,
// _IDLE and _IDLE_TIME. Unset values derive from the machine:
//
//   - memory for all workers together: what the machine has beyond the
//     store's own processes (poolBytes); one worker may hold 384 MiB of it;
//   - renders at once: one per CPU (1-16), and no more than the memory budget
//     has room for at 64 MiB each;
//   - 32 waiting renders per running one, each for up to three seconds;
//   - one waiting session worker per running render, for one minute (15s up to 256 MiB).
//
// RENDER_WORKER_IDLE=0 gives every render its own process.
func ConfigFromEnv(getenv func(string) string, m Machine) (Config, error) {
	c := Config{QueueTime: 3 * time.Second, Idle: -1, IdleTime: time.Minute, PoolBytes: m.poolBytes()}
	if m.Memory > 0 && m.Memory <= 256<<20 {
		c.IdleTime = 15 * time.Second
	}
	megabytes := 0
	ints := []struct {
		key  string
		into *int
	}{{"RENDER_WORKER_CONCURRENCY", &c.Concurrency}, {"RENDER_WORKER_QUEUE", &c.Queue}, {"RENDER_WORKER_MEMORY_MB", &megabytes}}
	for _, v := range ints {
		if raw := getenv(v.key); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				return Config{}, fmt.Errorf("invalid %s", v.key)
			}
			*v.into = n
		}
	}
	for _, v := range []struct {
		key  string
		into *time.Duration
	}{{"RENDER_WORKER_QUEUE_TIME", &c.QueueTime}, {"RENDER_WORKER_IDLE_TIME", &c.IdleTime}} {
		if raw := getenv(v.key); raw != "" {
			d, err := time.ParseDuration(raw)
			if err != nil {
				return Config{}, fmt.Errorf("invalid %s", v.key)
			}
			*v.into = d
		}
	}
	if raw := getenv("RENDER_WORKER_IDLE"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return Config{}, fmt.Errorf("invalid RENDER_WORKER_IDLE")
		}
		c.Idle = n
	}
	if megabytes > 0 {
		c.PoolBytes = int64(megabytes) << 20
	}
	if c.Concurrency == 0 {
		c.Concurrency = min(max(m.CPUs, 1), maxConcurrency)
		c.Concurrency = max(1, min(c.Concurrency, int(c.PoolBytes/sessionKeepBytes)))
	}
	c.WorkerBytes = min(DefaultWorkerBytes, c.PoolBytes)
	if c.Idle < 0 {
		c.Idle = c.Concurrency
	}
	if c.Queue == 0 {
		c.Queue = min(32*c.Concurrency, maxQueue)
	}
	if err := c.validate(); err != nil {
		return Config{}, fmt.Errorf("invalid RENDER_WORKER_* capacity: %w", err)
	}
	return c, nil
}
