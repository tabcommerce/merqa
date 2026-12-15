package exportgate

import (
	"context"
	"errors"
	"testing"
	"time"

	"tabcommerce.io/platform/membudget"
)

func TestExportSharesServerBudget(t *testing.T) {
	dir := t.TempDir()
	b := membudget.New(256<<20, 2)
	ctx := t.Context()
	stop, err := Listen(ctx, b, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	done, err := Export(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.Acquire(ctx, 100<<20, membudget.Background, time.Millisecond); !errors.Is(err, membudget.ErrBusy) {
		t.Fatal(err)
	}
	done()
	release, err := b.Acquire(ctx, 100<<20, membudget.Background, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	c, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if _, err = Export(c, dir); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
