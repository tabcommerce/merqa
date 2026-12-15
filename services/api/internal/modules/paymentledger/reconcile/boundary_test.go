package reconcile

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5/pgconn"
	"tabcommerce.io/platform/payments"
	"testing"
	"time"
)

func TestReconcileUsesPaymentsRoleOutsideTransactions(t *testing.T) {
	r, a, db := fixture(t)
	r.Resolve = func(ctx context.Context, m payments.Merchant) (payments.StatementReader, error) {
		if r.DB.Stat().AcquiredConns() != 0 {
			t.Fatal("connection held while resolving")
		}
		return statementFunc(func(ctx context.Context, s, e time.Time) ([]payments.StatementEntry, error) {
			if r.DB.Stat().AcquiredConns() != 0 {
				t.Fatal("connection held during statement read")
			}
			return nil, nil
		}), nil
	}
	if _, err := r.Turn(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, denied := range []string{"SELECT sealed FROM commerce.payment_grants", "INSERT INTO commerce.payment_reconciliation_runs DEFAULT VALUES"} {
		_, err := a.DB.Exec(t.Context(), denied)
		var failure *pgconn.PgError
		if !errors.As(err, &failure) || failure.Code != "42501" {
			t.Fatal("expected permission denial", err)
		}
	}
	due, err := r.Turn(t.Context())
	if err != nil || time.Until(due) < 23*time.Hour || time.Until(due) > 24*time.Hour {
		t.Fatal("next daily window", due, err)
	}
	var count int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM commerce.payment_captures").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}
