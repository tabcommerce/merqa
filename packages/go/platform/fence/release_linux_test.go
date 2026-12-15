//go:build linux

package fence

import (
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/platform/pgtest"
)

// On the machine the holder ran on, its witness is the proof: nobody has to vouch for a killed
// instance, and nobody can vouch away a live one by accident.
func TestKilledHolderIsReleasedByItsWitness(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	dir := witnessDir(t)
	cmd, holder, _ := startHolder(t, db, dir, false)
	if out, err := ReleaseStopped(t.Context(), db, dir); !errors.Is(err, ErrRunning) || out != nil {
		t.Fatalf("release under a locked witness: %+v, %v", out, err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	out, err := ReleaseStopped(t.Context(), db, dir)
	if err != nil || len(out) != 1 || out[0] != (Released{"worker", holder, 1, "witness"}) {
		t.Fatalf("release: %+v, %v", out, err)
	}
	if _, err := os.Stat(witnessPath(dir, holder)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("exited holder's witness left behind: %v", err)
	}
	if again, err := ReleaseStopped(t.Context(), db, dir); err != nil || len(again) != 0 {
		t.Fatalf("repeat release: %v, %v", again, err)
	}
	next := witnessed(t, db, dir, "worker")
	t.Cleanup(next.removeWitness)
	if err := next.Acquire(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := next.Slots()[0].Epoch; got != 2 {
		t.Fatalf("successor epoch %d", got)
	}
}

func TestReleaseRequiresEveryHolderToHaveExited(t *testing.T) {
	ctx := t.Context()
	db := pgtest.IsolatedPool(t)
	dir := witnessDir(t)
	owner := witnessed(t, db, dir, "all")
	t.Cleanup(owner.removeWitness)
	if err := owner.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	// The web holder exited; the worker still owns its witness.
	if err := owner.WitnessFiles()[0].Close(); err != nil {
		t.Fatal(err)
	}
	if out, err := ReleaseStopped(ctx, db, dir); !errors.Is(err, ErrRunning) || out != nil {
		t.Fatalf("partial release: %v, %v", out, err)
	}
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return owner.Check(ctx, tx) }); err != nil {
		t.Fatal(err)
	}
}
