package starter_test

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tabcommerce.io/platform/renderworker"
	"tabcommerce.io/themeproto/client"
)

// TestRenderCost is a measurement, not a check: it prints where the time of one
// storefront render of Base goes, so that decisions about reusing worker
// processes rest on numbers (audit SF2-10 part 4; architecture review roadmap A7).
//
//	PW_RENDER_COST=1 go test ./packages/go/starter -run TestRenderCost -v
//
// The worker is the process a store runs: merqa-render, under
// the kernel limits it sets itself on Linux.
//
// The last lines compare the two ways a host renders a public page, host work
// included: a process for every render, and a worker kept for the store and
// theme (renderworker.Pool.RunSession).
func TestRenderCost(t *testing.T) {
	if os.Getenv("PW_RENDER_COST") == "" {
		t.Skip("set PW_RENDER_COST=1 to measure")
	}
	const rounds = 60
	r, _ := reader(t)
	ctx := context.Background()
	median := func(run func() time.Duration) time.Duration {
		samples := make([]time.Duration, rounds)
		for i := range samples {
			samples[i] = run()
		}
		sort.Slice(samples, func(a, b int) bool { return samples[a] < samples[b] })
		return samples[rounds/2]
	}
	since := func(run func()) time.Duration { start := time.Now(); run(); return time.Since(start) }
	must := func(_ []byte, err error) {
		if err != nil {
			t.Fatal(err)
		}
	}

	for _, template := range []string{"index", "product", "collection"} {
		// A protocol executor can measure host preparation independently
		// without linking or timing engine internals.
		pool, err := renderworker.Self(renderworker.Config{Concurrency: 2, Queue: 8})
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		var input []byte
		var build time.Duration
		capture := client.WithExecutor(ctx, func(ctx context.Context, tenant string, prepare func() ([]byte, error)) ([]byte, error) {
			var err error
			build = since(func() { input, err = prepare() })
			if err != nil {
				return nil, err
			}
			return pool.Execute(ctx, tenant, input)
		})
		prepare := median(func() time.Duration {
			must(client.RenderPage(capture, r, template, bindings()))
			return build
		})
		process := median(func() time.Duration { return since(func() { must(pool.Execute(ctx, "cost", input)) }) })
		probe := median(func() time.Duration { return since(func() { must(pool.Execute(ctx, "cost", client.WorkerProbe())) }) })

		ms := func(d time.Duration) string { return fmt.Sprintf("%6.1f ms", float64(d.Microseconds())/1000) }
		// End to end, as a host renders a public page: a process per render, and a kept worker.
		endToEnd := func(idle int) time.Duration {
			host, err := renderworker.Self(renderworker.Config{Concurrency: 2, Queue: 8, Idle: idle})
			if err != nil {
				t.Fatal(err)
			}
			defer host.Close()
			hosted := client.WithWorkerReuse(client.WithTenant(client.WithSessionExecutor(client.WithExecutor(ctx, host.Run), host.RunSession), "cost"))
			render := func() { must(client.RenderPage(hosted, r, template, bindings())) }
			render()
			return median(func() time.Duration { return since(render) })
		}
		compared := fmt.Sprintf("\n  end to end, a process per render  %s\n  end to end, a kept worker         %s", ms(endToEnd(0)), ms(endToEnd(2)))
		t.Logf("%s (%s/%s, %d rounds, medians; request %d KiB)\n"+
			"  host: freeze theme + encode       %s\n"+
			"  worker as a process, empty probe  %s\n"+
			"  worker as a process, this page    %s%s",
			template, runtime.GOOS, runtime.GOARCH, rounds, len(input)>>10,
			ms(prepare), ms(probe), ms(process), compared)
	}
}

// TestRenderThroughput is a measurement too: how many home pages a host renders
// per second when every render gets a process, and when workers are kept. The
// pool has the capacity a service derives for this machine
// (renderworker.ConfigFromEnv); the load is closed-loop.
//
//	PW_RENDER_COST=1 go test ./packages/go/starter -run TestRenderThroughput -v
func TestRenderThroughput(t *testing.T) {
	if os.Getenv("PW_RENDER_COST") == "" {
		t.Skip("set PW_RENDER_COST=1 to measure")
	}
	const window = 6 * time.Second
	r, _ := reader(t)
	for _, clients := range []int{1, runtime.NumCPU(), 2 * runtime.NumCPU()} {
		for _, kept := range []bool{false, true} {
			env := map[string]string{}
			if !kept {
				env["RENDER_WORKER_IDLE"] = "0"
			}
			config, err := renderworker.ConfigFromEnv(func(k string) string { return env[k] }, renderworker.ThisMachine())
			if err != nil {
				t.Fatal(err)
			}
			host, err := renderworker.Self(config)
			if err != nil {
				t.Fatal(err)
			}
			hosted := client.WithWorkerReuse(client.WithSessionExecutor(client.WithExecutor(context.Background(), host.Run), host.RunSession))
			render := func() error {
				_, err := client.RenderPage(hosted, r, "index", bindings())
				return err
			}
			if err := render(); err != nil {
				t.Fatal(err)
			}
			var failed atomic.Int64
			var mu sync.Mutex
			var took []time.Duration
			var wg sync.WaitGroup
			start := time.Now()
			for client := 0; client < clients; client++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					var mine []time.Duration
					for time.Since(start) < window {
						began := time.Now()
						if render() != nil {
							failed.Add(1)
							continue
						}
						mine = append(mine, time.Since(began))
					}
					mu.Lock()
					took = append(took, mine...)
					mu.Unlock()
				}()
			}
			wg.Wait()
			elapsed := time.Since(start)
			host.Close()
			if len(took) == 0 {
				t.Fatalf("no render succeeded (%d failed)", failed.Load())
			}
			sort.Slice(took, func(a, b int) bool { return took[a] < took[b] })
			ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
			mode := "a process per render"
			if kept {
				mode = "kept workers        "
			}
			t.Logf("%s/%s %d CPUs, %d workers, %2d clients, %s: %6.1f renders/s, p50 %6.1f ms, p95 %6.1f ms, %d refused or failed",
				runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), config.Concurrency, clients, mode, float64(len(took))/elapsed.Seconds(), ms(took[len(took)/2]), ms(took[len(took)*95/100]), failed.Load())
		}
	}
}
