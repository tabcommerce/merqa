//go:build linux

package fence

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
)

const holderEnv = "FENCE_TEST_HOLDER_DSN"

// The test binary doubles as a lease holder that can be frozen or killed.
func TestMain(m *testing.M) {
	if dsn := os.Getenv(holderEnv); dsn != "" {
		if err := holdLease(dsn, os.Getenv("FENCE_TEST_HOLDER_DIR"), os.Getenv("FENCE_TEST_HOLDER_CHILD") == "1"); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

func holdLease(dsn, dir string, withChild bool) error {
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return err
	}
	l := ForRole(db, time.Hour, "worker")
	if err := l.Witness(dir); err != nil {
		return err
	}
	if err := l.Acquire(ctx); err != nil {
		return err
	}
	// An idle store holds no database session.
	db.Close()
	child := 0
	if withChild {
		cmd := exec.Command("sleep", "300")
		cmd.ExtraFiles = l.WitnessFiles()
		if err := cmd.Start(); err != nil {
			return err
		}
		child = cmd.Process.Pid
	}
	fmt.Printf("held %s %d\n", l.Slots()[0].Holder, child)
	time.Sleep(time.Hour)
	return nil
}

func startHolder(t *testing.T, db *pgxpool.Pool, dir string, withChild bool) (cmd *exec.Cmd, holder string, child int) {
	t.Helper()
	cmd = exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), holderEnv+"="+db.Config().ConnString(), "FENCE_TEST_HOLDER_DIR="+dir)
	if withChild {
		cmd.Env = append(cmd.Env, "FENCE_TEST_HOLDER_CHILD=1")
	}
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("holder did not start: %v", err)
	}
	fields := strings.Fields(line)
	if len(fields) != 3 || fields[0] != "held" {
		t.Fatalf("holder said %q", line)
	}
	child, _ = strconv.Atoi(fields[2])
	if child != 0 {
		t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	}
	return cmd, fields[1], child
}

// The proof needs a local file system. Where the temporary directory is on
// another kind (an overlay, a network share), production waits for expiry and
// there is nothing here to test.
func witnessDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if !WitnessSupported(dir) {
		t.Skipf("%s is not on a local file system", dir)
	}
	return dir
}

func witnessed(t *testing.T, db *pgxpool.Pool, dir, role string) *Lease {
	t.Helper()
	l := ForRole(db, time.Hour, role)
	if err := l.Witness(dir); err != nil {
		t.Fatal(err)
	}
	return l
}

// crash drops the holder's locks the way the kernel does when it dies.
func crash(l *Lease) {
	for _, w := range l.own {
		_ = w.file.Close()
	}
}

func leaseRow(t *testing.T, db *pgxpool.Pool, slot string) (holder string, epoch int64) {
	t.Helper()
	if err := db.QueryRow(t.Context(), "SELECT holder,fence FROM runtime_lease WHERE slot=$1", slot).Scan(&holder, &epoch); err != nil {
		t.Fatal(err)
	}
	return holder, epoch
}

func TestKilledHolderIsReplacedWithoutWaitingForExpiry(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	dir := witnessDir(t)
	cmd, holder, _ := startHolder(t, db, dir, false)
	next := witnessed(t, db, dir, "worker")
	held := heldBy(t, next.Acquire(t.Context()))
	if held.Holder != holder || held.Epoch != 1 || held.RetryAfter < 50*time.Minute {
		t.Fatalf("held %+v, holder %s", held, holder)
	}
	if next.ProveExited(holder) {
		t.Fatal("a running holder was declared exited")
	}
	// A frozen process is alive: it resumes with its lease and its sessions.
	if err := cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if next.ProveExited(holder) {
		t.Fatal("a frozen holder was declared exited")
	}
	heldBy(t, next.Acquire(t.Context()))
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	start := time.Now()
	if !next.ProveExited(holder) {
		t.Fatal("a killed holder was not recognised")
	}
	if err := next.Acquire(t.Context()); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("takeover took %v", took)
	}
	if got, epoch := leaseRow(t, db, "worker"); got != next.Slots()[0].Holder || epoch != 2 {
		t.Fatalf("lease row %s epoch %d", got, epoch)
	}
	if _, err := os.Stat(witnessPath(dir, holder)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("exited holder's witness left behind: %v", err)
	}
}

func TestHolderWithSurvivingChildIsNotReplaced(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	dir := witnessDir(t)
	cmd, holder, child := startHolder(t, db, dir, true)
	next := witnessed(t, db, dir, "worker")
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if next.ProveExited(holder) {
		t.Fatal("instance declared exited while its child still runs")
	}
	heldBy(t, next.Acquire(t.Context()))
	if err := syscall.Kill(child, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !next.ProveExited(holder) {
		if time.Now().After(deadline) {
			t.Fatal("exit of the last process was not recognised")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := next.Acquire(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestLiveHolderKeepsLeaseAgainstWitnessedSuccessor(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	dir := witnessDir(t)
	owner := witnessed(t, db, dir, "all")
	if err := owner.Acquire(t.Context()); err != nil {
		t.Fatal(err)
	}
	next := witnessed(t, db, dir, "all")
	for _, s := range owner.Slots() {
		if next.ProveExited(s.Holder) {
			t.Fatalf("live %s holder declared exited", s.Slot)
		}
	}
	if held := heldBy(t, next.Acquire(t.Context())); held.Holder != owner.Slots()[0].Holder {
		t.Fatalf("held %+v", held)
	}
	// The owner still renews and commits under its own epoch.
	if err := owner.Acquire(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, epoch := leaseRow(t, db, "web"); epoch != 1 {
		t.Fatalf("web epoch %d", epoch)
	}
}

func TestCopiedOrForeignWitnessProvesNothing(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	dir := witnessDir(t)
	owner := witnessed(t, db, dir, "worker")
	if err := owner.Acquire(t.Context()); err != nil {
		t.Fatal(err)
	}
	holder := owner.Slots()[0].Holder
	path := witnessPath(dir, holder)
	record, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// A copy under the same name is a different file that nobody locks.
	if err := os.Rename(path, path+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, record, 0o600); err != nil {
		t.Fatal(err)
	}
	next := witnessed(t, db, dir, "worker")
	if next.ProveExited(holder) {
		t.Fatal("a copied witness was accepted")
	}
	// The same file seen from another kernel boot, as after a restored volume.
	if err := os.Rename(path+".original", path); err != nil {
		t.Fatal(err)
	}
	crash(owner)
	real := bootID
	bootID = func() (string, error) { return "00000000-0000-4000-8000-000000000000", nil }
	accepted := next.ProveExited(holder)
	bootID = real
	if accepted {
		t.Fatal("a witness from another boot was accepted")
	}
	for _, name := range []string{"", "../" + holder, strings.ToUpper(holder), "not-a-holder"} {
		if next.ProveExited(name) {
			t.Fatalf("holder %q accepted", name)
		}
	}
	heldBy(t, next.Acquire(t.Context()))
	if !next.ProveExited(holder) {
		t.Fatal("the genuine witness of an exited holder was refused")
	}
	if next.ProveExited(holder) {
		t.Fatal("the same exit was reported twice")
	}
}

func TestExitedHolderHasExactlyOneSuccessor(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	dir := witnessDir(t)
	owner := witnessed(t, db, dir, "worker")
	if err := owner.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	holder := owner.Slots()[0].Holder
	crash(owner)
	const candidates = 8
	leases := make([]*Lease, candidates)
	for i := range leases {
		leases[i] = witnessed(t, db, dir, "worker")
	}
	start := make(chan struct{})
	results := make([]error, candidates)
	proved := make([]bool, candidates)
	var wg sync.WaitGroup
	for i, l := range leases {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			proved[i] = l.ProveExited(holder)
			results[i] = l.Acquire(ctx)
		}()
	}
	close(start)
	wg.Wait()
	winner := -1
	for i, err := range results {
		switch {
		case err == nil && winner == -1 && proved[i]:
			winner = i
		case err == nil:
			t.Fatalf("candidate %d also acquired (proved=%v)", i, proved[i])
		default:
			heldBy(t, err)
		}
	}
	if winner == -1 {
		t.Fatalf("no successor: %v", results)
	}
	if got, epoch := leaseRow(t, db, "worker"); got != leases[winner].Slots()[0].Holder || epoch != 2 {
		t.Fatalf("lease row %s epoch %d", got, epoch)
	}
	// The exited holder's identity can never come back.
	if err := owner.Acquire(ctx); !errors.Is(err, ErrLost) {
		t.Fatalf("stale holder reacquired: %v", err)
	}
	// The losers saw the winner alive and must keep waiting for it.
	for i, l := range leases {
		if i != winner && l.ProveExited(leases[winner].Slots()[0].Holder) {
			t.Fatalf("candidate %d declared the live winner exited", i)
		}
	}
}

func TestProofOfExitDoesNotDisplaceALaterHolder(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	dir := witnessDir(t)
	owner := witnessed(t, db, dir, "worker")
	if err := owner.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	crash(owner)
	slow := witnessed(t, db, dir, "worker")
	if !slow.ProveExited(owner.Slots()[0].Holder) {
		t.Fatal("exit not recognised")
	}
	// Another instance takes the expired lease first.
	if _, err := db.Exec(ctx, "UPDATE runtime_lease SET expires_at='-infinity'"); err != nil {
		t.Fatal(err)
	}
	quick := witnessed(t, db, dir, "worker")
	if err := quick.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if held := heldBy(t, slow.Acquire(ctx)); held.Holder != quick.Slots()[0].Holder || held.Epoch != 2 {
		t.Fatalf("held %+v", held)
	}
	if err := quick.Acquire(ctx); err != nil {
		t.Fatalf("live successor lost its lease: %v", err)
	}
}

func TestAllRoleReplacesBothExitedSlotsOrNeither(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	dir := witnessDir(t)
	web, worker := witnessed(t, db, dir, "web"), witnessed(t, db, dir, "worker")
	if err := web.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if err := worker.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	crash(web)
	all := witnessed(t, db, dir, "all")
	if held := heldBy(t, all.Acquire(ctx)); !all.ProveExited(held.Holder) {
		t.Fatal("web exit not recognised")
	}
	// The worker is alive, so the exited web slot stays where it is.
	if held := heldBy(t, all.Acquire(ctx)); held.Slot != "worker" || all.ProveExited(held.Holder) {
		t.Fatalf("held %+v", held)
	}
	if got, epoch := leaseRow(t, db, "web"); got != web.Slots()[0].Holder || epoch != 1 {
		t.Fatalf("partial takeover: web %s epoch %d", got, epoch)
	}
	crash(worker)
	if !all.ProveExited(worker.Slots()[0].Holder) {
		t.Fatal("worker exit not recognised")
	}
	if err := all.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	for _, slot := range []string{"web", "worker"} {
		if _, epoch := leaseRow(t, db, slot); epoch != 2 {
			t.Fatalf("%s epoch %d", slot, epoch)
		}
	}
}

func TestWitnessFilesAreRemovedOnReleaseAndSwept(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	dir := witnessDir(t)
	abandoned := witnessed(t, db, dir, "web")
	crash(abandoned)
	owner := witnessed(t, db, dir, "worker")
	if err := owner.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(left) != 1 || left[0] != witnessPath(dir, owner.Slots()[0].Holder) {
		t.Fatalf("after acquisition: %v", left)
	}
	if err := owner.Release(ctx, db); err != nil {
		t.Fatal(err)
	}
	if left, _ = filepath.Glob(filepath.Join(dir, "*")); len(left) != 0 {
		t.Fatalf("after release: %v", left)
	}
}

func TestWitnessRefusesUnsupportedDirectory(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	// procfs is not a filesystem where a lock file can live.
	l := ForRole(db, time.Minute, "worker")
	if err := l.Witness("/proc/self"); err == nil {
		t.Fatal("procfs accepted")
	}
	if l.ProveExited(l.Slots()[0].Holder) || len(l.WitnessFiles()) != 0 {
		t.Fatal("witness active without a directory")
	}
	// The lease still works by expiry.
	if err := l.Acquire(t.Context()); err != nil {
		t.Fatal(err)
	}
}
