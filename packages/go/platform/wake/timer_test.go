package wake

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestDueWorkRunsWithoutTraffic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(time.Minute)
		due := time.Now().Add(5 * time.Second)
		var runs atomic.Int32
		if err := s.Register("refund", func(ctx context.Context) (time.Time, error) {
			if !time.Now().Before(due) {
				runs.Add(1)
				return time.Time{}, nil
			}
			return due, nil
		}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go s.Run(ctx)
		time.Sleep(6 * time.Second)
		if runs.Load() != 1 {
			t.Fatalf("runs = %d", runs.Load())
		}
	})
}
func TestLostWakeIsRecoveredBySweep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(time.Minute)
		var pending, done atomic.Bool
		s.Register("delivery", func(context.Context) (time.Time, error) {
			if pending.Swap(false) {
				done.Store(true)
			}
			return time.Time{}, nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go s.Run(ctx)
		synctest.Wait()
		pending.Store(true)
		time.Sleep(time.Minute + time.Second)
		if !done.Load() {
			t.Fatal("safety sweep missed delivery")
		}
	})
}

func TestIdleSafetyChecksRunInSeparateTimeSlots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(time.Minute)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var scans atomic.Int32
		var busy, overlap atomic.Bool
		for _, name := range []string{"a", "b", "c"} {
			first := true
			if err := s.Register(name, func(context.Context) (time.Time, error) {
				if first {
					first = false
					return time.Time{}, nil
				}
				scans.Add(1)
				if busy.Swap(true) {
					overlap.Store(true)
				}
				time.Sleep(time.Millisecond)
				busy.Store(false)
				return time.Time{}, nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		go s.Run(ctx)
		time.Sleep(time.Minute + time.Second)
		if scans.Load() != 3 || overlap.Load() {
			t.Fatalf("safety checks=%d overlap=%v", scans.Load(), overlap.Load())
		}
	})
}
