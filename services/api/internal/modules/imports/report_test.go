package imports

import (
	"fmt"
	"testing"
)

func TestReconciliationReportMatchesSample(t *testing.T) {
	m := newMigration(t, 0)
	session := m.connected()
	session = m.must(m.service.StartWrite(t.Context(), m.actor, session.ID, session.Revision))
	for range 24 {
		if session.Job.State == JobCompleted {
			break
		}
		session = m.must(m.service.AdvanceJob(t.Context(), m.actor, session.ID, session.Job.ID, session.Revision))
	}
	if session.Job.State != JobCompleted {
		t.Fatal(session.Job.State, session.Job.ErrorClass)
	}
	report := session.Job.Report
	if report.Amounts["EUR"] != "108.00" || report.Amounts["USD"] != "39.00" || report.Counts["orders"] != 3 || report.Counts["reviews"] != 2 || report.Counts["collections"] != 7 || report.Counts["redirects"] != 1 || report.URLs == 0 || report.Covered != report.URLs {
		t.Fatalf("report: %+v", report)
	}
}

func TestImportSkipsExistingProductSlug(t *testing.T) {
	m := newMigration(t, 0)
	ctx := t.Context()
	if _, err := m.db.Exec(ctx, "insert into commerce.products(title,slug,status,product_kind) values ('Original','linen-shirt','active','simple')"); err != nil {
		t.Fatal(err)
	}
	s := m.connected()
	s = m.must(m.service.StartWrite(ctx, m.actor, s.ID, s.Revision))
	for range 24 {
		if s.Job.State == JobCompleted || s.Job.State == JobFailed {
			break
		}
		s = m.must(m.service.AdvanceJob(ctx, m.actor, s.ID, s.Job.ID, s.Revision))
	}
	if s.Job.State != JobCompleted || s.Job.Report.Counts["products"] != 3 || s.Job.Report.Counts["products_skipped"] != 1 || s.Job.Report.Skipped["products/202"] != (SkippedRecord{"slug_exists", "linen-shirt"}) || s.Job.Report.Skipped["reviews/602"].Reason == "" {
		t.Fatalf("%s %+v", s.Job.State, s.Job.Report)
	}
	var title string
	if err := m.db.QueryRow(ctx, "select title from commerce.products where slug='linen-shirt'").Scan(&title); err != nil || title != "Original" {
		t.Fatal(title, err)
	}
}

func TestImportSkipsExistingTermAndPageSlugs(t *testing.T) {
	m := newMigration(t, 0)
	ctx := t.Context()
	for _, stmt := range []string{"INSERT INTO commerce.product_tags(name,slug) VALUES('Local sale','sale')", "INSERT INTO commerce.content_entries(kind,title,slug,status) VALUES('page','Local about','about','publish')"} {
		if _, err := m.db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	s := m.connected()
	s = m.must(m.service.StartWrite(ctx, m.actor, s.ID, s.Revision))
	for range 24 {
		if s.Job.State == JobCompleted || s.Job.State == JobFailed {
			break
		}
		s = m.must(m.service.AdvanceJob(ctx, m.actor, s.ID, s.Job.ID, s.Revision))
	}
	if s.Job.State != JobCompleted || s.Job.Report.Skipped["product_tag/120"].Reason == "" || s.Job.Report.Skipped["content/701"].Reason == "" || s.Job.Report.Counts["products"] != 4 {
		t.Fatal(s.Job.State, s.Job.Report)
	}
}

// One customer holds an address. A shopper who registered before the import reached them is adopted and
// keeps the consent and the joining day the store recorded; a source customer whose address another
// customer holds is skipped with a reason, and the rest of the import completes.
func TestImportAdoptsAShopperAndSkipsATakenAddress(t *testing.T) {
	m := newMigration(t, 2)
	ctx := t.Context()
	run := func(s Session) Session {
		t.Helper()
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
	var shopper int64
	if err := m.db.QueryRow(ctx, `INSERT INTO commerce.customers(email,first_name,accepts_marketing,created_at)
VALUES ('Buyer1@Example.test','Local',true,'2026-05-04T12:00:00Z') RETURNING id`).Scan(&shopper); err != nil {
		t.Fatal(err)
	}
	s := run(m.connected())
	if n := s.Job.Report.Counts["customers_skipped"]; n != 0 || len(s.Job.Report.Skipped) != 0 {
		t.Fatalf("first run skipped: %+v", s.Job.Report)
	}
	var adopted, kept bool
	if err := m.db.QueryRow(ctx, `SELECT (SELECT count(*) = 1 AND max(id) = $1 FROM commerce.customers WHERE lower(email) = 'buyer1@example.test'),
 (SELECT accepts_marketing AND created_at = '2026-05-04T12:00:00Z' FROM commerce.customers WHERE id = $1)`, shopper).Scan(&adopted, &kept); err != nil || !adopted || !kept {
		t.Fatalf("the shopper was adopted %t and kept their consent and joining day %t: %v", adopted, kept, err)
	}

	// Between two runs the store's customer of source record 1000 takes another address, a new shopper
	// registers with the old one, and the source record changes.
	var imported int64
	if err := m.db.QueryRow(ctx, `UPDATE commerce.customers SET email = 'moved@example.test' WHERE lower(email) = 'buyer0@example.test' RETURNING id`).Scan(&imported); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO commerce.customers(email,first_name) VALUES ('buyer0@example.test','Newcomer')`,
		`UPDATE commerce.migrator_receipts SET content_digest = decode(repeat('00', 32), 'hex') WHERE target_type = 'customers' AND target_id = ` + fmt.Sprint(imported),
	} {
		if tag, err := m.db.Exec(ctx, stmt); err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := m.service.EndSession(ctx, m.actor, s.ID); err != nil {
		t.Fatal(err)
	}
	s = run(m.connected())
	if got := s.Job.Report.Skipped["customers/1000"]; got != (SkippedRecord{"email_exists", ""}) || s.Job.Report.Counts["customers_skipped"] != 1 || len(s.Job.Report.Skipped) != 1 {
		t.Fatalf("second run: %+v", s.Job.Report)
	}
	var email string
	var holders int
	if err := m.db.QueryRow(ctx, `SELECT (SELECT email FROM commerce.customers WHERE id = $1), (SELECT count(*) FROM commerce.customers WHERE lower(email) = 'buyer0@example.test')`, imported).Scan(&email, &holders); err != nil || email != "moved@example.test" || holders != 1 {
		t.Fatalf("after the skip the imported customer has %q and %d customers hold the address: %v", email, holders, err)
	}
}
