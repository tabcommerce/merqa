package imports

import (
	"net/http"
	"testing"

	"tabcommerce.io/platform/riverqueue"
)

// automatedCollections are rules every imported product can be judged by:
// one any titled product matches, one that needs a price (a variable product
// gets its price from its imported variants) and one by an imported tag.
func (m *migration) automatedCollections() {
	m.t.Helper()
	if _, err := m.db.Exec(m.t.Context(), `INSERT INTO commerce.collections(title,slug,mode,storefront_visible,sort_order,sources,rules) VALUES
		('Everything','everything','automated',true,'title','[]','{"match":"all","conditions":[{"field":"title","operator":"not_contains","value":"no such title"}]}'),
		('Priced','priced','automated',true,'title','[]','{"match":"all","conditions":[{"field":"price","operator":"gt","value":"0"}]}'),
		('In stock','in-stock','automated',true,'title','[]','{"match":"all","conditions":[{"field":"stock_status","operator":"eq","value":"instock"}]}')`); err != nil {
		m.t.Fatal(err)
	}
}

// membership reports the automated rows stored and how many a recompute of
// every collection for every product would still change.
func (m *migration) membership() (everything, priced, products, pending int) {
	m.t.Helper()
	ctx := m.t.Context()
	if err := m.db.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM commerce.collection_products l JOIN commerce.collections c ON c.id=l.collection_id WHERE c.slug='everything'),
		(SELECT count(*) FROM commerce.collection_products l JOIN commerce.collections c ON c.id=l.collection_id WHERE c.slug='priced'),
		(SELECT count(*) FROM commerce.products)`).Scan(&everything, &priced, &products); err != nil {
		m.t.Fatal(err)
	}
	tx, err := m.db.Begin(ctx)
	if err != nil {
		m.t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM commerce.recompute_collection_members('{0}','{0}'::bigint[],$1)`, m.actor.StoreID).Scan(&pending); err != nil {
		m.t.Fatal(err)
	}
	return
}

func TestFinishedImportPlacesItsProductsInAutomatedCollections(t *testing.T) {
	m := newMigration(t, 0)
	m.automatedCollections()
	s := m.connected()
	s = m.must(m.service.StartWrite(t.Context(), m.actor, s.ID, s.Revision))
	for range 24 {
		if s.Job.State == JobCompleted {
			break
		}
		if everything, _, products, _ := m.membership(); everything != 0 && products != 0 && s.Job.current().Resource == "products" {
			t.Fatal("membership recomputed before the run ended")
		}
		s = m.must(m.service.AdvanceJob(t.Context(), m.actor, s.ID, s.Job.ID, s.Revision))
	}
	if s.Job.State != JobCompleted {
		t.Fatal(s.Job.State)
	}
	everything, priced, products, pending := m.membership()
	if products == 0 || everything != products || priced == 0 || pending != 0 {
		t.Fatalf("everything %d, priced %d of %d products; a full recompute would change %d rows", everything, priced, products, pending)
	}
}

func TestStoppedImportPlacesTheProductsItWrote(t *testing.T) {
	m := newMigration(t, 0)
	m.automatedCollections()
	s := m.connected()
	s = m.must(m.service.StartWrite(t.Context(), m.actor, s.ID, s.Revision))
	for s.Job.current() != nil && s.Job.current().Resource != "customers" {
		s = m.must(m.service.AdvanceJob(t.Context(), m.actor, s.ID, s.Job.ID, s.Revision))
	}
	pending := riverqueue.WooImportPage{Store: m.actor.StoreID, Session: s.ID, Job: s.Job.ID, Revision: s.Revision}
	s = m.must(m.service.CommandJob(t.Context(), m.actor, s.ID, s.Job.ID, s.Revision, "stop"))
	if err := m.service.RunPage(t.Context(), pending); err != nil {
		t.Fatal(err)
	}
	everything, priced, products, changes := m.membership()
	if s.Job.State != "cancelled" || products == 0 || everything != products || priced == 0 || changes != 0 {
		t.Fatalf("%s: everything %d, priced %d of %d products; a full recompute would change %d rows", s.Job.State, everything, priced, products, changes)
	}
}

func TestFailedImportPlacesTheProductsItWrote(t *testing.T) {
	m := newMigration(t, 0)
	m.automatedCollections()
	s := m.connected()
	s = m.must(m.service.StartWrite(t.Context(), m.actor, s.ID, s.Revision))
	for s.Job.current() != nil && s.Job.current().Resource != "customers" {
		s = m.must(m.service.AdvanceJob(t.Context(), m.actor, s.ID, s.Job.ID, s.Revision))
	}
	m.site.Refuse(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	s = m.must(m.service.AdvanceJob(t.Context(), m.actor, s.ID, s.Job.ID, s.Revision))
	everything, priced, products, changes := m.membership()
	if s.Job.State != JobFailed || products == 0 || everything != products || priced == 0 || changes != 0 {
		t.Fatalf("%s %s: everything %d, priced %d of %d products; a full recompute would change %d rows", s.Job.State, s.Job.ErrorClass, everything, priced, products, changes)
	}
}
