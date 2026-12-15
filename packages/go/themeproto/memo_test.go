package themeproto

import (
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func TestMemoStore(t *testing.T) {
	store := &MemoStore{}
	calls := 0
	get := func(key string, value any, err error) (any, error) {
		return store.Memo(key, func() (any, error) { calls++; return value, err })
	}
	if v, err := get("a", 1, nil); v != 1 || err != nil {
		t.Fatalf("first = %v, %v", v, err)
	}
	if v, _ := get("a", 2, nil); v != 1 || calls != 1 {
		t.Fatalf("second = %v after %d computations: the first answer stays", v, calls)
	}
	// A failure is the moment's, not the theme's.
	if _, err := get("b", nil, errors.New("unreadable")); err == nil {
		t.Fatal("failure swallowed")
	}
	if v, err := get("b", 3, nil); v != 3 || err != nil {
		t.Fatalf("after a failure = %v, %v", v, err)
	}
	// Bounded: past the limit answers are computed, correct, and not kept.
	for i := 0; i < memoEntries+50; i++ {
		if v, _ := get(fmt.Sprintf("k%d", i), i, nil); v != i {
			t.Fatalf("k%d = %v", i, v)
		}
	}
	if kept := len(store.kept); kept != memoEntries {
		t.Fatalf("kept %d entries, limit %d", kept, memoEntries)
	}
	before := calls
	if v, _ := get("past-the-limit", 9, nil); v != 9 {
		t.Fatal("wrong answer past the limit")
	}
	if v, _ := get("past-the-limit", 10, nil); v != 10 || calls != before+2 {
		t.Fatalf("an answer past the limit was kept: %v", v)
	}
}

func TestMemoConcurrentFirstRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var store MemoStore
		var calls atomic.Int32
		release := make(chan struct{})
		for range 16 {
			go func() {
				v, err := store.Memo("schema", func() (any, error) {
					calls.Add(1)
					<-release
					return store.Memo("other", func() (any, error) { return 42, nil })
				})
				if err != nil || v != 42 {
					t.Errorf("got %v, %v", v, err)
				}
			}()
		}
		synctest.Wait()
		close(release)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatalf("computed %d times", calls.Load())
		}
	})
}

func TestMemoFailureReleasesWaitingReader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var store MemoStore
		release := make(chan struct{})
		go func() {
			_, _ = store.Memo("file", func() (any, error) { <-release; return nil, errors.New("read failed") })
		}()
		synctest.Wait()
		go func() {
			got, err := store.Memo("file", func() (any, error) { return "retry", nil })
			if err != nil || got != "retry" {
				t.Errorf("retry = %v, %v", got, err)
			}
		}()
		synctest.Wait()
		close(release)
	})
}
