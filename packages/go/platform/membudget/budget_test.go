package membudget

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBudgetQueue(t *testing.T) {
	b := New(256<<20, 2)
	ctx := t.Context()
	hold, err := b.Acquire(ctx, 100<<20, Background, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer hold()
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	queued := make(chan error, 1)
	go func() { _, err := b.Acquire(c, 64<<20, Background, time.Second); queued <- err }()
	waitFor(t, b, 1)
	if _, err := b.Acquire(ctx, 64<<20, Background, time.Millisecond); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	go func() { _, err := b.Acquire(c, 64<<20, Background, time.Second); queued <- err }()
	waitFor(t, b, 2)
	if _, err := b.Acquire(ctx, 64<<20, Background, time.Hour); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	cancel()
	for range 2 {
		if !errors.Is(<-queued, context.Canceled) {
			t.Fatal("cancel lost")
		}
	}
	hold()
	defer func() {
		if recover() == nil {
			t.Fatal("missing panic")
		}
		done, err := b.Acquire(ctx, 100<<20, Background, time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		done()
	}()
	done, err := b.Acquire(ctx, 100<<20, Background, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	panic("decode")
}
func waitFor(t *testing.T, b *Budget, n int) {
	t.Helper()
	until := time.Now().Add(time.Second)
	for time.Now().Before(until) {
		b.mu.Lock()
		got := len(b.wait)
		b.mu.Unlock()
		if got == n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("queue did not settle")
}
func TestCustomerFirst(t *testing.T) {
	b := New(256<<20, 4)
	ctx := t.Context()
	release, _ := b.Acquire(ctx, 100<<20, Background, time.Second)
	order := make(chan Priority, 2)
	for i, p := range []Priority{Background, Customer} {
		go func() {
			done, err := b.Acquire(ctx, 64<<20, p, time.Second)
			if err != nil {
				t.Error(err)
				return
			}
			defer done()
			order <- p
		}()
		waitFor(t, b, i+1)
	}
	release()
	if <-order != Customer || <-order != Background {
		t.Fatal("priority inverted")
	}
}

func TestCustomerBurstCannotStarveUploads(t *testing.T) {
	b := New(256<<20, 16)
	release, _ := b.Acquire(t.Context(), 100<<20, Customer, time.Second)
	order := make(chan Priority, 11)
	for i := range 11 {
		p := Customer
		if i == 0 {
			p = Background
		}
		go func() {
			done, err := b.Acquire(t.Context(), 100<<20, p, time.Second)
			if err != nil {
				t.Error(err)
				return
			}
			defer done()
			order <- p
		}()
		waitFor(t, b, i+1)
	}
	release()
	for i := range 11 {
		if <-order == Background && (i == 0 || i > 8) {
			t.Fatalf("background rank %d", i)
		}
	}
}

func TestParallelReceiptsScaleAndRelease(t *testing.T) {
	for _, mb := range []int64{256, 512} {
		b := New(mb<<20, 2)
		for range 2 {
			var done []func()
			for range mb / 32 {
				release, err := b.Receive()
				if err != nil {
					t.Fatal(err)
				}
				done = append(done, release)
			}
			if _, err := b.Receive(); !errors.Is(err, ErrBusy) {
				t.Fatal(err)
			}
			for _, release := range done {
				release()
				release()
			}
		}
	}
}

func TestRasterBorrowingUsesVisibleMemory(t *testing.T) {
	// 128 MiB and 208 MiB have the same minimum render capacity. Only the
	// latter has room to borrow the reserve for a single photo.
	for _, mb := range []int64{128, 207, 208, 216, 256, 512} {
		b := New(mb<<20, 2)
		for _, pixels := range []int64{12_000_000, 24_000_000} {
			jpeg := 32<<20 + 6*pixels
			cost := b.RasterCost(jpeg)
			release, err := b.Acquire(t.Context(), cost, Background, time.Second)
			if mb < 208 {
				if !errors.Is(err, ErrSize) {
					t.Fatalf("%d MiB: oversized decode got %v", mb, err)
				}
				continue
			}
			if err != nil {
				t.Fatalf("%d MiB, %d pixels: %v", mb, pixels, err)
			}
			if cost != min(jpeg, b.capacity) {
				t.Fatalf("%d MiB, charged %d for %d", mb, cost, jpeg)
			}
			release()
		}
	}
}
