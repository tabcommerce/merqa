package imports

import (
	"encoding/json"
	"os"
	"testing"
)

// The acceptance command records the query-only PHP/SQLite source before running this test.
// The regular suite always exercises the multi-currency recorded site in report_test.go.
func TestPHPRecordingReconciliation(t *testing.T) {
	file := os.Getenv("MERQA_WOO_RECORDING")
	if file == "" {
		file = "sourcetest/sample/sqlite-hpos.json"
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var items map[string][]json.RawMessage
	if err = json.Unmarshal(raw, &items); err != nil {
		t.Fatal(err)
	}
	m := newMigration(t, 0)
	m.site.UseRecording(t, items)
	session := m.connected()
	session = m.must(m.service.StartWrite(t.Context(), m.actor, session.ID, session.Revision))
	for range 24 {
		if session.Job.State == JobCompleted || session.Job.State == JobFailed {
			break
		}
		session = m.must(m.service.AdvanceJob(t.Context(), m.actor, session.ID, session.Job.ID, session.Revision))
	}
	j := session.Job
	if j.State != JobCompleted {
		t.Fatalf("stage %s: %s", j.current().Resource, j.ErrorClass)
	}
	wantCounts := map[string]int64{"products": 1, "variations": 1, "customers": 1, "orders": 1, "reviews": 1, "content": 2, "collections": 1, "redirects": 2}
	for kind, want := range wantCounts {
		if j.Report.Counts[kind] != want {
			t.Fatalf("%s: %d != %d", kind, j.Report.Counts[kind], want)
		}
	}
	var catalog bool
	if err := m.db.QueryRow(t.Context(), `select exists(select from commerce.product_brand_links join commerce.product_brands b on b.id=brand_id where b.name='Brand') and exists(select from commerce.product_tag_links join commerce.product_tags t on t.id=tag_id where t.name='Gift') and exists(select from commerce.product_options where name='Colour' and commerce.option_value_names(id) ? 'Green')`).Scan(&catalog); err != nil || !catalog {
		t.Fatal("product taxonomy", catalog, err)
	}
	var preserved bool
	if err := m.db.QueryRow(t.Context(), `select exists(select from commerce.order_refunds where amount=2 and ledger_refund_id is null and created_at='2020-01-02T00:00:00Z') and total_amount=17 and discount_total=3 and shipping_total=1.99 and tax_total=2 from commerce.orders where source='woo_import'`).Scan(&preserved); err != nil || !preserved {
		t.Fatal("source order totals", preserved, err)
	}
	if j.Report.URLs != 7 || j.Report.Covered != 6 {
		t.Fatal("URL coverage", j.Report)
	}
	if j.Report.Amounts["USD"] != "17.00" {
		t.Fatal(j.Report.Amounts)
	}
	got, _ := json.MarshalIndent(j.Report, "", "  ")
	t.Logf("PHP/SQLite reconciliation\n%s", got)
}
