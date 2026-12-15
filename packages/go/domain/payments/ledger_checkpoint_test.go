package payments

import (
	"testing"
	"time"
)

func TestCheckpointKeepsTheOriginalUnknownMutation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	a := Attempt{Store: "one", Checkout: "cart", Source: "woo:3", Revision: 1, ID: 1, Method: Online, ExpiresAt: now.Add(time.Hour)}
	l, _ := New(a)
	c := Command{Attempt: a, ID: "first", Digest: "digest", Operation: Prepare}
	work, _ := l.Claim(c, now, now.Add(time.Minute))
	raw, err := l.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := Restore(a, raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = restored.Claim(c, now, now.Add(time.Minute)); err == nil {
		t.Fatal("overlapping lease")
	}
	pending, ok := restored.OriginalCommand(WooState)
	if !ok || !pending.same(c) {
		t.Fatal("lost original native mutation")
	}
	if err = restored.Unknown(work, now); err != nil {
		t.Fatal(err)
	}
	next, _ := restored.Claim(pending, now, now.Add(time.Minute))
	if next.Action != WooState {
		t.Fatal("ambiguous prepare redispatched")
	}
	a.Source = "elsewhere"
	if _, err = Restore(a, raw); err == nil {
		t.Fatal("foreign source accepted")
	}
}
