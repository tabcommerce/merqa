package wake_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/wake"
)

func TestLocalWorkHintFollowsCommit(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	cfg := db.Config().ConnConfig
	var calls atomic.Int32
	wake.TraceWork(cfg, wake.NewCommitTracer(nil), func() { calls.Add(1) })
	ctx := t.Context()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	for _, commit := range []bool{false, true} {
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(ctx, `INSERT INTO river_job(kind,queue,args,state) VALUES ('fixture','default','{}','available'), ('fixture','default','{}','available')`)
		if err != nil {
			t.Fatal(err)
		}
		if calls.Load() != 0 {
			t.Fatal("uncommitted job woke runtime")
		}
		if commit {
			err = tx.Commit(ctx)
		} else {
			err = tx.Rollback(ctx)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("expected one committed hint, got %d", calls.Load())
	}
}
