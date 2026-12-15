package wake_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/wake"
)

// Run the producer in its own process, then kill it after the insert commits
// and before it can notify any worker. The replacement reads durable state.
func TestCommittedWorkIsProcessedAfterCrash(t *testing.T) {
	if dsn := os.Getenv("MERQA_WAKE_TEST_DSN"); dsn != "" {
		conn, err := pgx.Connect(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(t.Context(), "INSERT INTO wake_fixture VALUES (1)"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(os.Getenv("MERQA_WAKE_TEST_READY"), []byte("committed"), 0600); err != nil {
			t.Fatal(err)
		}
		<-t.Context().Done()
		return
	}
	db := pgtest.IsolatedPool(t)
	if _, err := db.Exec(t.Context(), "CREATE TABLE wake_fixture(id integer primary key)"); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(t.TempDir(), "committed")
	cmd := exec.Command(os.Args[0], "-test.run=^TestCommittedWorkIsProcessedAfterCrash$")
	cmd.Env = append(os.Environ(), "MERQA_WAKE_TEST_DSN="+db.Config().ConnString(), "MERQA_WAKE_TEST_READY="+ready)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("producer did not commit")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("producer exited before simulated crash")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := wake.New(0)
	var n int
	s.Register("catchup", func(ctx context.Context) (time.Time, error) {
		err := db.QueryRow(ctx, "DELETE FROM wake_fixture RETURNING id").Scan(&n)
		cancel()
		return time.Time{}, err
	})
	s.Run(ctx)
	if n != 1 {
		t.Fatal("committed work was not processed at restart")
	}
}
