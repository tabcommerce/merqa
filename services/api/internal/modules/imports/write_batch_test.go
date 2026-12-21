package imports

import (
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"testing"

	"tabcommerce.io/platform/riverqueue"
)

func TestBatchResumesFromCheckpoint(t *testing.T) {
	m := newMigration(t, 0)
	var rows []json.RawMessage
	for i := 1; i <= 153; i++ {
		rows = append(rows, json.RawMessage(fmt.Sprintf(`{"id":%d,"status":"pending","number":"OLD-%d","date_created_gmt":"2020-01-01T10:00:00","currency":"EUR","total":"0.11"}`, i, i)))
	}
	m.site.SetOrders(rows)
	s := m.connected()
	s = m.must(m.service.StartWrite(t.Context(), m.actor, s.ID, s.Revision))
	for s.Job.current().Resource != "orders" || s.Job.current().Count != 150 {
		if s.Job.State == JobFailed {
			t.Fatal(s.Job.ErrorClass)
		}
		s = m.must(m.service.AdvanceJob(t.Context(), m.actor, s.ID, s.Job.ID, s.Revision))
	}
	stale := riverqueue.WooImportPage{Store: m.actor.StoreID, Session: s.ID, Job: s.Job.ID, Revision: s.Revision}
	rebuilt := New(m.service.deps)
	if err := rebuilt.RunPage(t.Context(), stale); err != nil {
		t.Fatal(err)
	}
	if err := rebuilt.RunPage(t.Context(), stale); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		s = m.must(rebuilt.CurrentSession(t.Context(), m.actor.StoreID))
		if s.Job.State == JobCompleted {
			break
		}
		if err := rebuilt.RunPage(t.Context(), riverqueue.WooImportPage{Store: m.actor.StoreID, Session: s.ID, Job: s.Job.ID, Revision: s.Revision}); err != nil {
			t.Fatal(err)
		}
	}
	if s.Job.State != JobCompleted || s.Job.Report.Amounts["EUR"] != "16.83" || s.Job.Report.Counts["orders"] != 153 {
		t.Fatal(s.Job.State, s.Job.Report)
	}
	var n int
	if err := m.db.QueryRow(t.Context(), `SELECT count(*) FROM commerce.orders WHERE source='woo_import'`).Scan(&n); err != nil || n != 153 {
		t.Fatal(n, err)
	}
}

func TestCancelEndsBatchAndReportsPartial(t *testing.T) {
	m := newMigration(t, 0)
	s := m.connected()
	s = m.must(m.service.StartWrite(t.Context(), m.actor, s.ID, s.Revision))
	for s.Job.current().Resource != "variations" {
		s = m.must(m.service.AdvanceJob(t.Context(), m.actor, s.ID, s.Job.ID, s.Revision))
	}
	pending := riverqueue.WooImportPage{Store: m.actor.StoreID, Session: s.ID, Job: s.Job.ID, Revision: s.Revision}
	s = m.must(m.service.CommandJob(t.Context(), m.actor, s.ID, s.Job.ID, s.Revision, "stop"))
	if err := m.service.RunPage(t.Context(), pending); err != nil {
		t.Fatal(err)
	}
	if s.Job.State != "cancelled" || s.Job.Report.Counts["products"] != 4 || s.Job.Report.Counts["orders"] != 0 {
		t.Fatal(s.Job)
	}
}
func TestImportContextSuppressesSideEffects(t *testing.T) {
	m := newMigration(t, 0)
	cfg := m.db.Config().Copy()
	cfg.ConnConfig.RuntimeParams["merqa.cdn_purge"] = "on"
	hosted, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer hosted.Close()
	deps := m.service.deps
	deps.DB = hosted
	m.service = New(deps)
	s := m.connected()
	var before int64
	if err := m.db.QueryRow(t.Context(), `SELECT coalesce(max(generation),0) FROM edge_cache_state`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	s = m.must(m.service.StartWrite(t.Context(), m.actor, s.ID, s.Revision))
	for range 24 {
		s = m.must(m.service.AdvanceJob(t.Context(), m.actor, s.ID, s.Job.ID, s.Revision))
		var generation, mail, deliveries, purges int64
		if err := m.db.QueryRow(t.Context(), `SELECT coalesce(max(generation),0),(SELECT count(*) FROM notification_deliveries),(SELECT count(*) FROM app_event_deliveries),(SELECT count(*) FROM commerce.cdn_purge_outbox) FROM edge_cache_state`).Scan(&generation, &mail, &deliveries, &purges); err != nil {
			t.Fatal(err)
		}
		if s.Job.State == JobCompleted {
			if generation != before+1 || purges != 1 || mail != 0 || deliveries != 0 {
				t.Fatal(generation, mail, deliveries, purges)
			}
			return
		}
		if generation != before || purges != 0 || mail != 0 || deliveries != 0 {
			t.Fatal(generation, mail, deliveries, purges)
		}
	}
	t.Fatal("unfinished import")
}
