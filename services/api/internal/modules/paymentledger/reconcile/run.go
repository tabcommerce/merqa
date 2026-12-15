package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	"tabcommerce.io/platform/enginemetrics"
	"tabcommerce.io/platform/payments"
)

type Runner struct {
	Observe func(enginemetrics.Payment)
	DB      *pgxpool.Pool
	Store   string
	Resolve func(context.Context, payments.Merchant) (payments.StatementReader, error)
	Logger  *slog.Logger
}

func (r Runner) Turn(ctx context.Context) (time.Time, error) {
	q := ledgerdb.New(r.DB)
	sample, err := q.FailOrphanReconciliation(ctx, r.Observe != nil)
	if err != nil {
		return time.Time{}, err
	}
	if r.Observe != nil {
		r.Observe(enginemetrics.Payment{Updated: time.Now().Unix(), Pending: sample.Pending, Oldest: sample.Oldest.Time.Unix(), Findings: sample.Findings})
	}
	account, err := q.ReconciliationDue(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	if !account.Ready {
		return account.DueAt.Time, nil
	}
	m := payments.Merchant{Provider: account.Provider, Mode: account.Mode, Account: account.Merchant, Generation: account.Generation, Source: account.Source, Store: r.Store}
	start, end := window(m.Provider, time.Now())
	run, err := q.StartReconciliation(ctx, ledgerdb.StartReconciliationParams{Provider: m.Provider, Mode: m.Mode, Merchant: m.Account, WindowStart: pgtype.Timestamptz{Time: start, Valid: true}, WindowEnd: pgtype.Timestamptz{Time: end, Valid: true}})
	if err != nil {
		return time.Time{}, err
	}
	// All provider I/O finishes before opening the short findings transaction.
	var statement []payments.StatementEntry
	for range 2 {
		lookup, cancel := context.WithTimeout(ctx, 2*time.Minute)
		var reader payments.StatementReader
		reader, err = r.Resolve(lookup, m)
		if err == nil {
			statement, err = reader.Statement(lookup, run.WindowStart.Time, run.WindowEnd.Time)
		}
		cancel()
		if ctx.Err() != nil {
			return time.Time{}, ctx.Err()
		}
		if err == nil || errors.Is(err, payments.ErrUnauthorized) {
			break
		}
	}
	fail := func(reason string) (time.Time, error) {
		_, saveErr := q.FinalizeReconciliation(ctx, ledgerdb.FinalizeReconciliationParams{ID: run.ID, Status: "failed", Failure: reason})
		r.Logger.WarnContext(ctx, "payment reconciliation failed", "provider", m.Provider, "reason", reason, "run_id", run.ID)
		return time.Now(), saveErr
	}
	if err != nil {
		return fail("provider_unavailable")
	}
	var rows []ledgerdb.ReconcileLedgerRow
	ids := make([]string, 0, len(statement))
	observed := make(map[string]time.Time, len(statement))
	for _, entry := range statement {
		if entry.At.Before(run.WindowStart.Time) || !entry.At.Before(run.WindowEnd.Time) {
			continue
		}
		ids = append(ids, entry.ID)
		observed[entry.ID] = entry.At
	}
	rows, err = q.ReconcileLedger(ctx, ledgerdb.ReconcileLedgerParams{StatementIds: ids, Provider: m.Provider, Mode: m.Mode, Merchant: m.Account, WindowStart: run.WindowStart, WindowEnd: run.WindowEnd})
	if err != nil {
		return fail("ledger_unavailable")
	}
	ledger := make([]payments.StatementEntry, len(rows))
	for i, x := range rows {
		at := x.FactsAt.Time
		if observedAt, ok := observed[x.FactsTxn]; ok {
			at = observedAt
		}
		ledger[i] = payments.StatementEntry{ID: x.FactsTxn, Amount: x.FactsAmount, Currency: x.FactsCurrency, Status: x.FactsStatus, At: at}
	}
	findings, err := match(run.WindowStart.Time, run.WindowEnd.Time, ledger, statement)
	if err != nil {
		return fail("ambiguous_reference")
	}
	if err = r.complete(ctx, m, run, findings); err != nil {
		return fail("findings_unavailable")
	}
	return time.Now(), nil
}
func (r Runner) complete(ctx context.Context, m payments.Merchant, run ledgerdb.StartReconciliationRow, findings []finding) error {
	data, err := json.Marshal(findings)
	if err != nil {
		return err
	}
	var fresh int64
	err = pgx.BeginFunc(ctx, r.DB, func(tx pgx.Tx) error {
		q := ledgerdb.New(tx)
		count, err := q.FinalizeReconciliation(ctx, ledgerdb.FinalizeReconciliationParams{ID: run.ID, Status: "completed"})
		if err != nil || count == 0 {
			return err
		}
		fresh, err = q.SaveReconciliationFindings(ctx, ledgerdb.SaveReconciliationFindingsParams{Provider: m.Provider, Mode: m.Mode, Merchant: m.Account, WindowStart: run.WindowStart, WindowEnd: run.WindowEnd, Findings: data})
		return err
	})
	if err == nil && fresh > 0 {
		r.Logger.WarnContext(ctx, "payment reconciliation findings", "provider", m.Provider, "new_findings", fresh, "run_id", run.ID)
	}
	return err
}
