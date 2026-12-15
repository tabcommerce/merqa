package media

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

type probeBucket struct {
	mode    string
	keys    map[string][]byte
	deleted int
}

func (b *probeBucket) Prefix() string { return "media/fixture/" }
func (b *probeBucket) Put(_ context.Context, k string, v []byte, _ string) error {
	b.keys[k] = v
	if b.mode == "write" || b.mode == "write_and_cleanup" {
		return errors.New("lost write response")
	}
	return nil
}
func (b *probeBucket) Delete(_ context.Context, k string) error {
	if b.mode == "cleanup" || b.mode == "write_and_cleanup" {
		return errors.New("delete denied")
	}
	delete(b.keys, k)
	b.deleted++
	return nil
}
func (b *probeBucket) AnonymousRead(_ context.Context, k string, origin bool) (int, []byte, error) {
	if strings.HasSuffix(k, "/private") && b.mode == "private_placeholder" {
		return 200, []byte("CDN error page"), nil
	}
	if strings.HasSuffix(k, "/private") && b.mode == "private_unavailable" {
		return 503, nil, nil
	}
	if strings.HasSuffix(k, "/private") && b.mode != "leak" && !(origin && b.mode == "origin-leak") {
		return 403, nil, nil
	}
	if b.mode == "public" {
		return 404, nil, nil
	}
	return 200, b.keys[k], nil
}
func TestProbeRejectsUnsafeOrBrokenBuckets(t *testing.T) {
	for _, mode := range []string{"write", "public", "leak", "origin-leak"} {
		b := &probeBucket{mode: mode, keys: map[string][]byte{}}
		if err := probe(t.Context(), b); err == nil {
			t.Errorf("%s accepted", mode)
		}
	}
}
func TestProbeObjectsAlwaysCleaned(t *testing.T) {
	for _, mode := range []string{"", "write", "public", "leak"} {
		b := &probeBucket{mode: mode, keys: map[string][]byte{}}
		err := probe(t.Context(), b)
		if (err == nil) != (mode == "") || len(b.keys) != 0 || b.deleted < 1 {
			t.Errorf("%s: %v, %d objects remaining", mode, err, len(b.keys))
		}
	}
}

func (b *probeBucket) Open(_ context.Context, k string) (io.ReadCloser, int64, error) {
	data := b.keys[k]
	return io.NopCloser(bytes.NewReader(data)), int64(len(data)), nil
}

// UseProbeBucket replaces the object service for external-package route tests.
func UseProbeBucket(l *Library, mode string) {
	l.checkStorage = func(ctx context.Context, _ probeStore) error {
		return probe(ctx, &probeBucket{mode: mode, keys: map[string][]byte{}})
	}
}

func TestMediaProbePrivateReadRequiresSuccessfulResponse(t *testing.T) {
	for _, mode := range []string{"private_unavailable", "private_placeholder"} {
		b := &probeBucket{mode: mode, keys: map[string][]byte{}}
		if got := probe(t.Context(), b); got != errProbePrivateUnverified {
			t.Fatalf("%s: got %v", mode, got)
		}
	}
}

func TestMediaProbeCleanupFailureTakesPrecedence(t *testing.T) {
	b := &probeBucket{mode: "write_and_cleanup", keys: map[string][]byte{}}
	if got := probe(t.Context(), b); got != errProbeCleanup {
		t.Fatalf("ambiguous write and failed cleanup returned %v", got)
	}
}
