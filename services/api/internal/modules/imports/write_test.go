package imports

import (
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/imports/stages"
)

func TestReceiptUpdatesExistingCustomer(t *testing.T) {
	m := newMigration(t, 0)
	session := m.connected()
	write := func(name string) int64 {
		ctx := t.Context()
		var id int64
		err := pgx.BeginFunc(ctx, m.db, func(tx pgx.Tx) error {
			raw, _ := json.Marshal(map[string]any{"id": 401, "first_name": name, "registered_at": "2020-02-01 09:00:00", "email": "a@example.test"})
			var err error
			id, err = writeObject(ctx, tx, session, "customers", "customer", raw, func(target int64) (int64, error) { return stages.WriteCustomer(ctx, tx, target, raw, nil) })
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := write("Sam")
	if write("Sam") != id || write("Jo") != id {
		t.Fatal("unstable identity")
	}
	var name string
	var count int
	if err := m.db.QueryRow(t.Context(), `SELECT count(*),max(first_name) FROM commerce.customers WHERE email='a@example.test'`).Scan(&count, &name); err != nil || count != 1 || name != "Jo" {
		t.Fatal(count, name, err)
	}
}

func TestRerunIsIdempotent(t *testing.T) {
	m := newMigration(t, 0)
	ctx := t.Context()
	run := func(s Session) Session {
		s = m.must(m.service.StartWrite(ctx, m.actor, s.ID, s.Revision))
		for range 24 {
			if s.Job.State == JobCompleted {
				return s
			}
			if s.Job.State == JobFailed {
				t.Fatal(s.Job.current().Resource, s.Job.ErrorClass)
			}
			s = m.must(m.service.AdvanceJob(ctx, m.actor, s.ID, s.Job.ID, s.Revision))
		}
		t.Fatal("unfinished import")
		return s
	}
	s := run(m.connected())
	type snapshot struct{ orders, products, receipts, id int64 }
	read := func() snapshot {
		var v snapshot
		if err := m.db.QueryRow(ctx, `select (select count(*) from commerce.orders),(select count(*) from commerce.products),(select count(*) from commerce.migrator_receipts),(select id from commerce.orders where number='WC-501')`).Scan(&v.orders, &v.products, &v.receipts, &v.id); err != nil {
			t.Fatal(err)
		}
		return v
	}
	first := read()
	s = run(s)
	if got := read(); got != first {
		t.Fatal("rerun", got, first)
	}
	if err := m.service.EndSession(ctx, m.actor, s.ID); err != nil {
		t.Fatal(err)
	}
	m.site.SetOrders([]json.RawMessage{json.RawMessage(`{"id":501,"status":"pending","number":"WC-501","date_created_gmt":"2020-01-01T10:00:00","currency":"EUR","total":"23.45"}`)})
	s = run(m.connected())
	if got := read(); got != first || s.Job.Report.Amounts["EUR"] != "23.45" {
		t.Fatal("changed source", got, s.Job.Report)
	}
	var changed bool
	if err := m.db.QueryRow(ctx, `select total_amount=23.45 from commerce.orders where id=$1`, first.id).Scan(&changed); err != nil || !changed {
		t.Fatal(changed, err)
	}
}
