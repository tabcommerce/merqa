package starter_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tabcommerce.io/platform/renderworker"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/values"
)

// hostileTheme is a theme whose index template is body.
func hostileTheme(body string, more map[string]string) themeproto.Reader {
	files := map[string][]byte{
		"config/settings_schema.json": []byte(`[{"name":"theme_info","theme_contract_version":1}]`),
		"layout/theme.liquid":         []byte(`{{content_for_layout}}`),
		"templates/index.liquid":      []byte(body),
	}
	for name, content := range more {
		files[name] = []byte(content)
	}
	return themeproto.OverlayReader{Base: themeproto.FSReader{}, Files: files}
}

// The acceptance cases for a theme that tries to take the store down. Each
// runs in a real worker process (merqa-render, under the limits
// a store's worker has) while the Base home page keeps rendering beside it.
// Every one is ended within its budget, the process running the pool goes on,
// and no render of the healthy theme fails.
func TestHostileThemeIsEndedWithinBudgetWhileTheStoreRenders(t *testing.T) {
	pool, err := renderworker.Self(renderworker.Config{Concurrency: 4, Idle: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx := client.WithWorkerReuse(client.WithTenant(client.WithSessionExecutor(client.WithExecutor(context.Background(), pool.Run), pool.RunSession), "store"))
	base, _ := reader(t)
	healthy := func() error {
		page, err := client.RenderPage(ctx, base, "index", bindings())
		if err == nil && !strings.Contains(string(page), "</html>") {
			err = errors.New("the home page is incomplete")
		}
		return err
	}
	if err := healthy(); err != nil {
		t.Fatalf("the healthy theme before any hostile one: %v", err)
	}

	megabyte := strings.Repeat("x", 1<<20)
	for name, c := range map[string]struct {
		theme themeproto.Reader
		data  values.Bindings
		// want is what may end it: a budget the engine names, or its wall time.
		want []string
	}{
		"endless loop": {
			theme: hostileTheme(`{% for a in (1..10000) %}{% for b in (1..10000) %}{% for c in (1..10000) %}{% assign n = a | plus: b %}{% endfor %}{% endfor %}{% endfor %}`, nil),
			// 2,000,000 steps, or two seconds on a machine too busy to get there.
			want: []string{"render budget exceeded", "deadline exceeded"},
		},
		"giant output": {
			theme: hostileTheme(`{% for a in (1..10000) %}{{ flood }}{% endfor %}`, nil),
			data:  values.Bindings{"flood": megabyte[:64<<10]},
			want:  []string{"render budget exceeded"},
		},
		"deep recursion": {
			theme: hostileTheme(`{% render 'again' %}`, map[string]string{"snippets/again.liquid": `{% render 'again' %}`}),
			want:  []string{"maximum depth"},
		},
		// A megabyte more is kept every round; no single value is over the
		// engine's per-value limit.
		"oversized allocation": {
			theme: hostileTheme(`{% assign kept = "" | split: "," %}{% for i in (1..10000) %}{% assign piece = big | append: i | split: "~" %}{% assign kept = kept | concat: piece %}{% endfor %}{{ kept | size }}`, nil),
			data:  values.Bindings{"big": megabyte[:1<<20-8]},
			want:  []string{"render budget exceeded"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			stop := make(chan struct{})
			var beside sync.WaitGroup
			failures := make(chan error, 64)
			for n := 0; n < 2; n++ {
				beside.Go(func() {
					for {
						select {
						case <-stop:
							return
						default:
						}
						if err := healthy(); err != nil {
							failures <- err
							return
						}
					}
				})
			}
			started := time.Now()
			_, err := client.RenderPage(ctx, c.theme, "index", c.data)
			took := time.Since(started)
			close(stop)
			beside.Wait()
			close(failures)
			if err == nil || !slices.ContainsFunc(c.want, func(want string) bool { return strings.Contains(err.Error(), want) }) {
				t.Fatalf("ended by %v, want one of %q", err, c.want)
			}
			// The engine's wall time is 2 s and the pool's 3 s.
			if took > 4*time.Second {
				t.Fatalf("took %s to end", took)
			}
			for err := range failures {
				t.Fatalf("a render of the healthy theme beside it failed: %v", err)
			}
			if err := healthy(); err != nil {
				t.Fatalf("the healthy theme afterwards: %v", err)
			}
		})
	}
	// The engine's budgets are not the only bound. A worker that holds more
	// than a worker may, whatever the reason, is refused the memory by the
	// kernel (Linux) and ends; the store renders on.
	if _, err := os.Stat("/proc/self/statm"); err == nil {
		unbounded := themeproto.DefaultLimits
		unbounded.MaxBuiltBytes, unbounded.Timeout = 0, 0
		small, err := renderworker.Self(renderworker.Config{Concurrency: 2, WorkerBytes: 96 << 20})
		if err != nil {
			t.Fatal(err)
		}
		hungry := hostileTheme(`{% assign kept = "" | split: "," %}{% for i in (1..10000) %}{% assign piece = big | append: i | split: "~" %}{% assign kept = kept | concat: piece %}{% endfor %}{{ kept | size }}`, nil)
		_, err = client.RenderPage(client.WithExecutor(t.Context(), small.Run), hungry, "index", values.Bindings{"big": megabyte[:1<<20-8]}, client.Options{Limits: unbounded})
		if !errors.Is(err, renderworker.ErrProcess) || errors.Is(err, renderworker.ErrMemory) {
			t.Fatalf("a worker without the engine's allocation budget: %v", err)
		}
		if err := healthy(); err != nil {
			t.Fatalf("the healthy theme after a worker met its memory limit: %v", err)
		}
	}
}
