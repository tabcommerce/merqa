package seo

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
)

func TestSummariesCachedPerGeneration(t *testing.T) {
	f := &fakeCatalog{counts: map[string]map[string]int{"us.en_US": {"products": 3}}}
	svc := newService(t, f, directory())
	var generation atomic.Int64
	generation.Store(4)
	svc.deps.Generation = func(context.Context, uuid.UUID) (int64, error) { return generation.Load(), nil }
	summaries := func() int {
		f.mu.Lock()
		defer f.mu.Unlock()
		n := 0
		for _, call := range f.calls {
			if strings.HasSuffix(call, "  0") {
				n++
			}
		}
		return n
	}
	store := uuid.New()
	ctx := context.Background()
	if _, err := svc.Index(ctx, store, "https://shop.test"); err != nil {
		t.Fatal(err)
	}
	first := summaries()
	if first != 3 {
		t.Fatalf("summary calls = %d, want one per market language", first)
	}
	if _, err := svc.Robots(ctx, store, "https://shop.test", true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Index(ctx, store, "https://shop.test"); err != nil {
		t.Fatal(err)
	}
	if got := summaries(); got != first {
		t.Fatalf("repeat reads read the catalog again: %d calls", got)
	}
	generation.Store(5)
	if _, err := svc.Index(ctx, store, "https://shop.test"); err != nil {
		t.Fatal(err)
	}
	if got := summaries(); got != 2*first {
		t.Fatalf("new generation: %d calls, want %d", got, 2*first)
	}
	if _, err := svc.Index(ctx, uuid.New(), "https://shop.test"); err != nil {
		t.Fatal(err)
	}
	if got := summaries(); got != 3*first {
		t.Fatalf("another store reused summaries: %d calls", got)
	}
}
