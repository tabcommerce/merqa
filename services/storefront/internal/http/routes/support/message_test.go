package support

import (
	"testing"
	"time"
)

func TestVisitorUploadBudget(t *testing.T) {
	var budget uploadBudget
	now := time.Date(2026, 12, 24, 23, 59, 59, 0, time.UTC)
	if delay := budget.reserve(now, 512<<20-1); delay != 0 {
		t.Fatal(delay)
	}
	if delay := budget.reserve(now, 2); delay != 1 {
		t.Fatalf("unexpected retry interval %d", delay)
	}
	if delay := budget.reserve(now, 1); delay != 0 {
		t.Fatal("denied attempt consumed the remaining byte")
	}
	if delay := budget.reserve(now, 1); delay != 1 {
		t.Fatal("allowed upload after exhaustion")
	}
	if delay := budget.reserve(now.Add(time.Second), 512<<20); delay != 0 {
		t.Fatal("UTC day did not reset")
	}
}
