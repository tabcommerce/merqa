package platformhttp

import (
	"fmt"
	"strconv"
	"testing"
	"time"
)

// A full key table makes room by dropping the key whose window started first: new keys are never locked out (a
// flood of junk keys cannot deny sign-in to everyone else on the process), and a tracked key's count survives
// until the table has turned over completely.
func TestWindowLimiterFullTableEvictsOldestKey(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	l := &WindowLimiter{Limit: 1, Window: time.Minute, MaxKeys: 3}
	for i := 0; i < 3; i++ {
		if !l.Allow(fmt.Sprint("k", i), now.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("k%d refused below the table limit", i)
		}
	}
	if !l.Allow("new", now.Add(3*time.Second)) {
		t.Fatal("a new key was locked out of a full table")
	}
	if l.Allow("k1", now.Add(4*time.Second)) || l.Allow("k2", now.Add(4*time.Second)) || l.Allow("new", now.Add(4*time.Second)) {
		t.Fatal("a tracked key lost its limit")
	}
	if len(l.buckets) != 3 {
		t.Fatalf("table holds %d keys, want 3", len(l.buckets))
	}
	// Expired windows still free room first.
	later := now.Add(2 * time.Minute)
	if !l.Allow("k1", later) {
		t.Fatal("expired windows were not freed")
	}
}

func TestWindowLimiterEvictionAfterRenewalAndClockReversal(t *testing.T) {
	base := time.Unix(1_800_000_000, 0)
	l := &WindowLimiter{Limit: 1, Window: 10 * time.Second, MaxKeys: 4}
	allow := func(key string, seconds int) bool {
		return l.Allow(key, base.Add(time.Duration(seconds)*time.Second))
	}
	if !allow("renewed", 0) || !allow("live", 8) || !allow("earlier", 4) || !allow("early", 5) || !allow("renewed", 10) {
		t.Fatal("initial windows and renewal should be allowed")
	}
	// Neither insertion order nor last access identifies the earliest start.
	if !allow("backdated", 7) || allow("early", 7) || allow("live", 7) || allow("renewed", 7) {
		t.Fatal("inserting at capacity should evict only the earliest window")
	}
	// At the exact boundary both early and backdated have expired.
	if !allow("new", 17) || len(l.buckets) != 3 || allow("live", 17) || allow("renewed", 17) {
		t.Fatalf("expired windows should be swept before evicting live windows (size %d)", len(l.buckets))
	}
}

func TestWindowLimiterDistinctKeysAtDefaultCapacity(t *testing.T) {
	const capacity = 1 << 16
	base := time.Unix(1_800_000_000, 0)
	l := &WindowLimiter{Limit: 1, Window: time.Hour}
	for i := range capacity + 10 {
		if !l.Allow(strconv.Itoa(i), base.Add(time.Duration(i))) {
			t.Fatalf("refused fresh key %d", i)
		}
	}
	now := base.Add(time.Second)
	if len(l.buckets) != capacity || !l.Allow("fresh", now) || l.Allow("fresh", now) || l.Allow(strconv.Itoa(capacity), now) {
		t.Fatal("flood changed capacity, locked out a new caller or reset a recent window")
	}
}

// Time only distinct-key misses at capacity, with all windows still live.
func BenchmarkWindowLimiterFullTable(b *testing.B) {
	for _, size := range []int{4096, 65536} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			l := &WindowLimiter{Limit: 1, Window: time.Hour, MaxKeys: size}
			keys := make([]string, 2*size)
			now := time.Unix(1_800_000_000, 0)
			for i := range keys {
				keys[i] = strconv.Itoa(i)
				if i < size {
					l.Allow(keys[i], now)
					now = now.Add(time.Nanosecond)
				}
			}
			i := size
			for b.Loop() {
				l.Allow(keys[i], now)
				i = (i + 1) % len(keys)
				now = now.Add(time.Nanosecond)
			}
		})
	}
}

func TestWindowLimiterEqualStartsKeepNewerKeys(t *testing.T) {
	l := &WindowLimiter{Limit: 1, Window: time.Hour, MaxKeys: 3}
	now := time.Unix(1_800_000_000, 0)
	for _, key := range []string{"a", "b", "c", "d", "e"} {
		if !l.Allow(key, now) {
			t.Fatalf("new key %s refused", key)
		}
	}
	for _, key := range []string{"c", "d", "e"} {
		if l.Allow(key, now) {
			t.Fatalf("newer key %s lost its quota", key)
		}
	}
}

func TestWindowLimiterConcurrentCallsShareQuota(t *testing.T) {
	l := &WindowLimiter{Limit: 10, Window: time.Hour}
	now := time.Unix(1_800_000_000, 0)
	results := make(chan bool, 32)
	for range cap(results) {
		go func() { results <- l.Allow("shared", now) }()
	}
	allowed := 0
	for range cap(results) {
		if <-results {
			allowed++
		}
	}
	if allowed != l.Limit {
		t.Fatalf("allowed %d concurrent requests, want %d", allowed, l.Limit)
	}
}
