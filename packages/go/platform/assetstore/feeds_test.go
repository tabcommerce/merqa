package assetstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/google/uuid"
)

// Pause at a specific source offset so observers can examine both publication boundaries.
type pausedFeedSource struct {
	*bytes.Reader
	before int
	paused chan struct{}
	resume chan struct{}
}

func (r *pausedFeedSource) Read(p []byte) (int, error) {
	if r.before == 0 {
		close(r.paused)
		<-r.resume
		r.before = -1
	}
	if r.before > 0 {
		p = p[:min(len(p), r.before)]
	}
	n, err := r.Reader.Read(p)
	if r.before > 0 {
		r.before -= n
	}
	return n, err
}

func TestFeedConcurrentDirectoryPutsPublishCompleteBytes(t *testing.T) {
	root := t.TempDir()
	s := NewDirectoryThemeObjects(root)
	id := uuid.New()
	body := bytes.Repeat([]byte("export"), 16384)
	sum := sha256.Sum256(body)
	final := filepath.Join(root, "feeds", id.String(), fmt.Sprintf("%x", sum))
	start := func(before int) (func(), <-chan error) {
		src := &pausedFeedSource{Reader: bytes.NewReader(body), before: before, paused: make(chan struct{}), resume: make(chan struct{})}
		release := sync.OnceFunc(func() { close(src.resume) })
		done := make(chan error, 1)
		finished := make(chan struct{})
		go func() { defer close(finished); done <- s.PutFeed(context.Background(), id, sum, int64(len(body)), src) }()
		t.Cleanup(func() { release(); <-finished })
		select {
		case <-src.paused:
		case err := <-done:
			t.Fatalf("PUT stopped before controlled read: %v", err)
		}
		return release, done
	}
	check := func(published bool) {
		t.Helper()
		got, err := os.ReadFile(final)
		if !published && errors.Is(err, os.ErrNotExist) {
			return
		}
		if err != nil || sha256.Sum256(got) != sum {
			t.Fatalf("published bytes differ from digest (size=%d, err=%v)", len(got), err)
		}
	}
	finishA, doneA := start(4096)
	check(false)
	finishB, doneB := start(0)
	check(false)
	finishA()
	if err := <-doneA; err != nil {
		t.Fatal(err)
	}
	check(true)
	finishB()
	if err := <-doneB; err != nil {
		t.Fatal(err)
	}
	check(true)
}

func TestFeedDeleteRemovesInterruptedDirectoryPuts(t *testing.T) {
	root := t.TempDir()
	s := NewDirectoryThemeObjects(root)
	id := uuid.New()
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("old")))
	other := fmt.Sprintf("%x", sha256.Sum256([]byte("new"))) + ".partial-1"
	dir := filepath.Join(root, "feeds", id.String())
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{sum, sum + ".partial", sum + ".partial-1", sum + ".partial-2", other} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := s.DeleteFeed(t.Context(), id, sum); err != nil {
			t.Fatal(err)
		}
	}
	left, err := os.ReadDir(dir)
	if err != nil || len(left) != 1 || left[0].Name() != other {
		t.Fatal("unexpected files after reclaim", left, err)
	}
}
