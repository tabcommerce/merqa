package bytecache

import (
	"testing"
	"time"
)

func TestEvictsLeastRecentlyUsedByBytes(t *testing.T) {
	c := New[string, []byte](Options{MaxBytes: 10})
	c.Add("a", []byte("aaaa"), 4)
	c.Add("b", []byte("bbbb"), 4)
	if _, ok := c.Get("a"); !ok { // a is now the most recent
		t.Fatal("a missing")
	}
	c.Add("c", []byte("cccc"), 4)
	if _, ok := c.Get("b"); ok {
		t.Fatal("least recently used entry kept past the byte limit")
	}
	if _, ok := c.Get("a"); !ok {
		t.Fatal("recent entry evicted")
	}
	if c.Bytes() != 8 {
		t.Fatalf("bytes = %d", c.Bytes())
	}
	if c.Add("huge", make([]byte, 11), 11) {
		t.Fatal("entry over the limit accepted")
	}
	c.Add("a", []byte("a"), 1) // replacing frees the old size
	if c.Bytes() != 5 {
		t.Fatalf("bytes after replace = %d", c.Bytes())
	}
}

func TestEntriesExpire(t *testing.T) {
	now := time.Unix(1000, 0)
	c := New[string, int](Options{MaxBytes: 100, TTL: time.Minute, Now: func() time.Time { return now }})
	c.Add("a", 1, 1)
	now = now.Add(59 * time.Second)
	if _, ok := c.Get("a"); !ok {
		t.Fatal("expired early")
	}
	now = now.Add(2 * time.Second)
	if _, ok := c.Get("a"); ok {
		t.Fatal("served after TTL")
	}
	if c.Bytes() != 0 {
		t.Fatalf("expired entry still counted: %d", c.Bytes())
	}
}
