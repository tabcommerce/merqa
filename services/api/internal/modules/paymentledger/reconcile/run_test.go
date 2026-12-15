package reconcile

import (
	"bufio"
	"context"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"testing"
	"time"
)

type statementFunc func(context.Context, time.Time, time.Time) ([]payments.StatementEntry, error)

func (f statementFunc) Statement(ctx context.Context, start, end time.Time) ([]payments.StatementEntry, error) {
	return f(ctx, start, end)
}
func fixture(t *testing.T) (Runner, Admin, *pgxpool.Pool) {
	t.Helper()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	_, err := db.Exec(t.Context(), `INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed,enrollment_pending) VALUES ('stripe','test',1,'native','acct_fixture','x',false)`)
	if err != nil {
		t.Fatal(err)
	}
	const roles = "../../../../../../db/roles/"
	pay := roletest.Committed(t, db, roles+"payments.sql", "recon_pay_")
	api := roletest.Committed(t, db, roles+"api.sql", "recon_api_")
	return Runner{DB: pay, Store: store.String(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}, Admin{DB: api}, db
}

func TestInterruptedRunIsRetried(t *testing.T) {
	if dsn := os.Getenv("MERQA_RECON_CHILD_DSN"); dsn != "" {
		cfg, err := pgxpool.ParseConfig(dsn)
		if err != nil {
			t.Fatal(err)
		}
		cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
			_, err := conn.Exec(ctx, "SET ROLE "+pgx.Identifier{os.Getenv("MERQA_RECON_CHILD_ROLE")}.Sanitize())
			return err
		}
		db, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		r := Runner{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Resolve: func(context.Context, payments.Merchant) (payments.StatementReader, error) {
			return statementFunc(func(ctx context.Context, _, _ time.Time) ([]payments.StatementEntry, error) {
				fmt.Println("reading statement")
				<-ctx.Done()
				return nil, ctx.Err()
			}), nil
		}}
		_, err = r.Turn(t.Context())
		t.Fatal("child returned", err)
	}
	r, admin, db := fixture(t)
	var role string
	if err := r.DB.QueryRow(t.Context(), "SELECT current_user").Scan(&role); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	proc := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInterruptedRunIsRetried$")
	proc.Env = append(os.Environ(), "MERQA_RECON_CHILD_DSN="+db.Config().ConnString(), "MERQA_RECON_CHILD_ROLE="+role)
	pipe, err := proc.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = proc.Start(); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(pipe)
	if !scanner.Scan() || scanner.Text() != "reading statement" {
		t.Fatal("worker failed before statement read", scanner.Text(), scanner.Err())
	}
	var originalStart, originalEnd time.Time
	if err := db.QueryRow(ctx, "SELECT window_start,window_end FROM commerce.payment_reconciliation_runs WHERE status='running'").Scan(&originalStart, &originalEnd); err != nil {
		t.Fatal(err)
	}
	if err := proc.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := proc.Wait(); err == nil {
		t.Fatal("expected interrupted process")
	}
	r.Resolve = func(context.Context, payments.Merchant) (payments.StatementReader, error) {
		return statementFunc(func(_ context.Context, s, e time.Time) ([]payments.StatementEntry, error) {
			if !s.Equal(originalStart) || !e.Equal(originalEnd) {
				t.Fatal("window changed")
			}
			return nil, nil
		}), nil
	}
	if _, err := r.Turn(ctx); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := db.QueryRow(ctx, "SELECT status FROM commerce.payment_reconciliation_runs").Scan(&status); err != nil || status != "completed" {
		t.Fatal(status, err)
	}
	if err := admin.Request(ctx); err != nil {
		t.Fatal(err)
	}
	attempts := 0
	r.Resolve = func(context.Context, payments.Merchant) (payments.StatementReader, error) {
		attempts++
		return nil, payments.ErrUnknown
	}
	if _, err := r.Turn(ctx); err != nil {
		t.Fatal(err)
	}
	var reason string
	if err := db.QueryRow(ctx, "SELECT failure FROM commerce.payment_reconciliation_runs WHERE status='failed'").Scan(&reason); err != nil || reason != "provider_unavailable" || attempts != 2 {
		t.Fatal(reason, attempts, err)
	}
}
